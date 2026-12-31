package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"strm115/backend/internal/bot"
	"strm115/backend/internal/btresource"
	"strm115/backend/internal/buildinfo"
	"strm115/backend/internal/client/anibt"
	"strm115/backend/internal/client/bangumi"
	"strm115/backend/internal/client/bangumidata"
	"strm115/backend/internal/client/dmhy"
	"strm115/backend/internal/client/garden"
	"strm115/backend/internal/client/imagecache"
	"strm115/backend/internal/client/mikan"
	"strm115/backend/internal/client/p115"
	"strm115/backend/internal/client/subshare"
	"strm115/backend/internal/client/tguser"
	"strm115/backend/internal/client/tmdb"
	"strm115/backend/internal/client/tmdbimage"
	"strm115/backend/internal/httpapi"
	"strm115/backend/internal/model"
	"strm115/backend/internal/netproxy"
	"strm115/backend/internal/service"
	"strm115/backend/internal/storage"
	"sync"
	"syscall"
	"time"
)

type shareRequest struct {
	URL string `json:"url" binding:"required"`
}

func main() {
	showVersion := flag.Bool("version", false, "输出构建版本并退出")
	flag.Parse()
	if *showVersion {
		if err := json.NewEncoder(os.Stdout).Encode(buildinfo.Current()); err != nil {
			log.Fatal(err)
		}
		return
	}
	// 加载当前目录中的环境配置。
	_ = godotenv.Load(".env")
	_ = godotenv.Load("../.env")
	httpPort := os.Getenv("HTTP_PORT")
	if httpPort == "" {
		httpPort = "3002"
	}
	port, portErr := strconv.Atoi(httpPort)
	if portErr != nil || port < 1024 || port > 65535 || strconv.Itoa(port) != httpPort {
		log.Fatal("HTTP_PORT 必须是 1024～65535 之间的整数")
	}
	user, pass, secret := os.Getenv("ADMIN_USERNAME"), os.Getenv("ADMIN_PASSWORD"), os.Getenv("JWT_SECRET")
	if user == "" || pass == "" || secret == "" {
		panic("ADMIN_USERNAME, ADMIN_PASSWORD and JWT_SECRET must be configured")
	}
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "../data"
	}
	instanceLock, err := storage.LockInstance(dataDir)
	if err != nil {
		log.Fatal(err)
	}
	defer instanceLock.Close()
	initCtx, initCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	database, err := storage.Open(initCtx, filepath.Join(dataDir, "cinema115.db"))
	if err != nil {
		initCancel()
		log.Fatal(err)
	}
	defer func() {
		if err := database.Close(); err != nil {
			log.Printf("关闭数据库: %v", err)
		}
	}()
	classification, classificationErr := service.OpenMediaClassification(initCtx, filepath.Join(dataDir, "classification.yaml"))
	if classificationErr != nil {
		log.Printf("分类规则未加载，可从管理端修正后重新加载: %v", classificationErr)
	}
	recognitionSettings, recognitionErr := service.OpenRecognitionSettings(initCtx, filepath.Join(dataDir, "recognition"))
	if recognitionErr != nil {
		log.Printf("识别词表未加载，可从管理端修正后重新加载: %v", recognitionErr)
	}
	accounts, err := service.OpenP115AccountsSQLite(initCtx, database, dataDir, secret)
	if err != nil {
		initCancel()
		log.Fatal(err)
	}
	migration, err := database.ImportLegacyJobs(initCtx, filepath.Join(dataDir, "reshare-jobs"))
	initCancel()
	if err != nil {
		_ = database.Close()
		log.Fatal(err)
	}
	if !migration.AlreadyDone {
		log.Printf("旧转存任务迁移完成：导入 %d，数据库已有 %d；原 JSON 保留", migration.Imported, migration.Skipped)
	}
	r := gin.New()
	r.Use(gin.Recovery())
	// 记录路由模板，避免将播放凭证写入访问日志。
	r.Use(func(c *gin.Context) {
		c.Next()
		if c.Request.Method == http.MethodGet && c.FullPath() == "/api/admin/logs" && c.Writer.Status() < 400 {
			return // Successful log polling is not an operational event.
		}
		log.Printf("%s %s %d", c.Request.Method, c.FullPath(), c.Writer.Status())
	})
	r.Use(corsMiddleware())
	r.GET("/api/health", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "strm115"}) })
	auth := service.NewPortalAuth(database, user, pass, secret)
	httpapi.RegisterPortalAuth(r, auth)
	admin := r.Group("/api/admin")
	admin.Use(httpapi.PortalAuthenticated(auth), httpapi.PortalAdminOnly())
	networkProxyStore, err := service.NewSessionStore(filepath.Join(dataDir, "network-proxy.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	networkProxy, err := service.NewNetworkProxy(networkProxyStore, netproxy.Default)
	if err != nil {
		log.Fatal(err)
	}
	defer netproxy.Default.CloseIdleConnections()
	httpapi.RegisterNetworkProxy(admin, networkProxy)
	cd2Store, err := service.NewSessionStore(filepath.Join(dataDir, "cd2-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	cd2Connections, err := service.NewCD2Connections(cd2Store)
	if err != nil {
		log.Fatal(err)
	}
	defer cd2Connections.Close()
	httpapi.RegisterCD2(admin, cd2Connections)
	admin.GET("/version", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, buildinfo.Current())
	})
	admin.GET("/me", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"username": c.GetString("admin_username")}) })
	httpapi.RegisterPortalInvites(admin, auth)
	httpapi.RegisterNamingTemplates(admin, database)
	httpapi.RegisterDetailSearchSettings(admin, database)
	httpapi.RegisterMediaClassification(admin, classification)
	httpapi.RegisterRecognition(admin, recognitionSettings)
	catalog := r.Group("/api/catalog")
	catalog.Use(httpapi.PortalAuthenticated(auth))
	tmdbService := service.NewTMDBService(tmdb.New(os.Getenv("TMDB_API_KEY")), database)
	httpapi.RegisterMediaNaming(admin, service.MediaNaming{Templates: database, Metadata: tmdbService})
	httpapi.RegisterTMDB(admin, tmdbService)
	httpapi.RegisterTVNumbering(admin, tmdbService)
	httpapi.RegisterTMDB(catalog, tmdbService)
	generationLogs := &service.GenerationLogs{}
	if err := generationLogs.EnablePersistence(filepath.Join(dataDir, "logs")); err != nil {
		log.Printf("日志文件未能启用，暂保留最近记录：%v", err)
	}
	defer func() {
		if err := generationLogs.Close(); err != nil {
			log.Printf("关闭日志文件：%v", err)
		}
	}()
	mikanService := service.NewMikanService(mikan.New(), generationLogs)
	httpapi.RegisterMikan(admin, mikanService)
	dmhyService := service.NewDmhyService(dmhy.New())
	dmhyService.Logs = generationLogs
	httpapi.RegisterDmhy(admin, dmhyService)
	animeDiscovery := bangumi.New()
	animeBindings := &service.AnimeBindingService{Entries: database, Subjects: animeDiscovery, Mikan: mikanService, Anibt: service.NewAnibtService(anibt.New()), Garden: service.NewGardenService(garden.New())}
	animeBindings.Mikan.CatalogLinks = database
	animeBindings.Anibt.CatalogLinks = database
	animeBindings.Garden.CatalogLinks = database
	animePreviews := &service.AnimePreviewService{Repository: database, Bindings: animeBindings}
	cloudClient := p115.NewCloudClient()
	downloadCoordinator := &service.CloudDownloadCoordinator{}
	animeAdmin := &service.AnimeAdminService{Store: database, Bindings: animeBindings, Previews: animePreviews, Discovery: animeDiscovery, Accounts: accounts, Directories: p115.NewShareClient(), Naming: &service.AnimeNamingService{Metadata: tmdbService, Templates: database, Links: bangumidata.New()}, Offline: cloudClient, SubmitGateway: cloudClient, DownloadCoordinator: downloadCoordinator, Logs: generationLogs}
	httpapi.RegisterAnime(admin, animeAdmin)
	animeDiscoveryRunner := &service.AnimeDiscoveryRunner{Admin: animeAdmin, Feeds: animeBindings}
	animeAdmin.StatusGateway = cloudClient
	animeFiles := p115.NewShareClient()
	animeFiles.ReadRetryDelays = nil
	animeAdmin.FileGateway = animeFiles
	animeAdmin.OrganizationGateway = animeFiles
	animeStatusRunner := &service.AnimeStatusRunner{Admin: animeAdmin}
	gyingStore, err := service.NewSessionStore(filepath.Join(dataDir, "gying-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	gyingService, err := service.NewGyingService(gyingStore)
	if err != nil {
		log.Fatal(err)
	}
	gyingService.Logs = generationLogs
	httpapi.RegisterGying(admin, gyingService, tmdbService, generationLogs)
	woniuStore, err := service.NewSessionStore(filepath.Join(dataDir, "woniu-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	woniuService, err := service.NewWoniuService(woniuStore)
	if err != nil {
		log.Fatal(err)
	}
	woniuService.Logs = generationLogs
	httpapi.RegisterWoniu(admin, woniuService, tmdbService)
	jyingStore, err := service.NewSessionStore(filepath.Join(dataDir, "jying-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	jyingService, err := service.NewJyingService(jyingStore)
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterJying(admin, jyingService, tmdbService)
	nanShareStore, err := service.NewSessionStore(filepath.Join(dataDir, "nanshare-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	nanShareService, err := service.NewNanShareService(nanShareStore)
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterNanShare(admin, nanShareService, generationLogs)
	tgtoDriveStore, err := service.NewSessionStore(filepath.Join(dataDir, "tgtodrive-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	tgtoDriveService, err := service.NewTgtoDriveService(tgtoDriveStore)
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterTgtoDrive(admin, tgtoDriveService, generationLogs)
	imageCacheBytes := tmdbimage.DefaultMaxBytes
	if configured := strings.TrimSpace(os.Getenv("TMDB_IMAGE_CACHE_MAX_GB")); configured != "" {
		gigabytes, parseErr := strconv.ParseInt(configured, 10, 64)
		if parseErr != nil || gigabytes < 1 || gigabytes > 1000 {
			log.Fatal("TMDB_IMAGE_CACHE_MAX_GB 必须是 1 到 1000 之间的整数")
		}
		imageCacheBytes = gigabytes << 30
	}
	tmdbImages, err := tmdbimage.New(filepath.Join(dataDir, "tmdb-images"), imageCacheBytes)
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterTMDBImages(r, tmdbImages)
	mikanImages, err := imagecache.NewMikan(filepath.Join(dataDir, "mikan-images"))
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterMikanImages(r, mikanImages)
	bangumiImages, err := imagecache.NewBangumi(filepath.Join(dataDir, "bangumi-images"))
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterBangumiImages(r, bangumiImages)
	anibtImages, err := imagecache.NewAnibt(filepath.Join(dataDir, "anibt-images"))
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterAnibtImages(r, anibtImages)
	gardenImages, err := imagecache.NewGarden(filepath.Join(dataDir, "garden-images"))
	if err != nil {
		log.Fatalf("Garden image cache: %v", err)
	}
	httpapi.RegisterGardenImages(r, gardenImages)

	gyingImages, err := imagecache.NewGying(filepath.Join(dataDir, "gying-images"))
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterGyingImages(r, gyingImages)
	woniuImages, err := imagecache.NewWoniu(filepath.Join(dataDir, "woniu-images"))
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterWoniuImages(r, woniuImages)
	embySecrets, err := service.NewSessionStore(filepath.Join(dataDir, "emby-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	embyService, err := service.NewEmbyService(embySecrets, database)
	if err != nil {
		log.Fatal(err)
	}
	embyService.Logs = generationLogs
	embyImages, err := imagecache.NewEmby(filepath.Join(dataDir, "emby-images"), embyService.PosterRequest)
	if err != nil {
		log.Fatal(err)
	}
	embyService.Posters = embyImages
	httpapi.RegisterEmby(r, admin, embyService)
	httpapi.RegisterMediaQuality(admin, service.MediaQuality{Store: database, Library: embyService})
	httpapi.RegisterWebsiteCatalog(catalog, embyService)
	recentUpdates := &service.RecentUpdatesService{Source: embyService, Metadata: tmdbService}
	httpapi.RegisterRecentUpdates(admin, recentUpdates)
	httpapi.RegisterRecentUpdates(catalog, recentUpdates)
	resourceMatcher := service.NewResourceMatchService(tmdbService, embyService)
	httpapi.RegisterResourceMatch(admin, resourceMatcher)
	httpapi.RegisterResourceMatch(catalog, resourceMatcher)
	member := r.Group("/api/me", httpapi.PortalAuthenticated(auth))
	follows := &service.FollowService{Store: database, TMDB: tmdbService, Library: embyService, ResourceMatcher: resourceMatcher}
	httpapi.RegisterFollows(member, follows)
	httpapi.RegisterWebsiteNotifications(member, database)
	httpapi.RegisterFollowAdmin(admin, follows)
	cloudDownloadStore, err := service.NewSessionStore(filepath.Join(dataDir, "cloud-download-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	cloudDownloadSettings, err := service.NewCloudDownloadSettings(cloudDownloadStore)
	if err != nil {
		log.Fatal(err)
	}
	cloudDownloadSettings.ValidateAccount = accounts.ValidatePrimary
	cloudDownloadSettings.PrimaryID = accounts.PrimaryID
	shareTransferStore, err := service.NewSessionStore(filepath.Join(dataDir, "share-transfer-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	shareTransferSettings, err := service.NewShareTransferSettings(shareTransferStore)
	if err != nil {
		log.Fatal(err)
	}
	shareTransferSettings.ValidateAccount = accounts.ValidatePrimary
	shareTransferSettings.PrimaryID = accounts.PrimaryID
	cloudDownloads := &service.CloudDownloadService{Accounts: accounts, Client: cloudClient, Coordinator: downloadCoordinator}
	httpapi.RegisterCloudDownload(admin, accounts, cloudDownloadSettings, cloudDownloads, cloudClient, p115.NewShareClient())
	organizeStore, err := service.NewSessionStore(filepath.Join(dataDir, "manual-organize.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	organizeEngine, err := service.NewOrganizeEngine(organizeStore, accounts, p115.NewShareClient(), tmdbService, database)
	if err != nil {
		log.Fatal(err)
	}
	animeAdmin.ReserveOrganization = organizeEngine.ReserveDirectoryWork
	mediaInitCtx, mediaInitCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	mediaOrganizer, err := service.OpenMediaOrganizerSQLite(mediaInitCtx, database, dataDir, secret, tmdbService, database, classification, accounts, p115.NewShareClient(), organizeEngine.ReserveDirectoryWork)
	mediaInitCancel()
	if err != nil {
		log.Fatal(err)
	}
	mediaOrganizer.SetCD2(cd2Connections)
	mediaOrganizer.Logs = generationLogs
	mediaOrganizer.Refresh = embyService
	httpapi.RegisterMediaOrganize(admin, mediaOrganizer)
	downloadResources := service.NewDownloadResources(animeBindings.Garden, mikanService, &btresource.HTTPReader{})
	downloadResources.Dmhy = dmhyService
	downloadResources.Gying = gyingService
	downloadOrganize := service.NewDownloadOrganize(organizeEngine, downloadResources, cloudDownloads, cloudDownloadSettings, cloudClient)
	subtitleLibrary := subshare.New(filepath.Join(dataDir, "subtitle-library"))
	githubSubtitleStore, err := service.NewSessionStore(filepath.Join(dataDir, "subtitle-github.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	githubSubtitleSettings, err := service.NewSubtitleGitHubSettings(githubSubtitleStore, subtitleLibrary)
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterSubtitleGitHubSettings(admin, githubSubtitleSettings)
	downloadOrganize.Subtitles = subtitleLibrary
	downloadOrganize.SubtitleAttachments = filepath.Join(dataDir, "subtitle-attachments")
	httpapi.RegisterSubtitleLibrary(admin, subtitleLibrary)
	subtitleStore, err := service.NewSessionStore(filepath.Join(dataDir, "subtitle-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	assrtService, err := service.NewAssrtService(subtitleStore)
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterAssrt(admin, assrtService)
	httpapi.RegisterDownloadOrganize(admin, downloadOrganize)
	admin.POST("/p115/share/parse", func(c *gin.Context) {
		var req shareRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "分享链接不能为空"})
			return
		}
		info, err := p115.ParseShareURL(req.URL)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, info)
	})
	shareAPI := httpapi.NewShareAPI(func() string { return "" })
	shareAPI.Logs = generationLogs
	if root := os.Getenv("STRM_ROOT"); root != "" {
		shareAPI.OutputRoot = root
	}
	automation, err := service.NewAutomationStore(filepath.Join(dataDir, "automation.json"), shareAPI.OutputRoot, "")
	if err != nil {
		log.Fatal(err)
	}
	shareAPI.BaseURL = func() string { return automation.Value().Generation.BaseURL }
	automation.PrimaryID = accounts.PrimaryID
	automation.ValidateAccount = accounts.ValidatePrimary
	primaryCookie := func(id string) string {
		if id == "" {
			return ""
		}
		account, err := accounts.Primary(id)
		if err != nil {
			return ""
		}
		return account.Cookie
	}
	shareCookie := func() string { return primaryCookie(automation.Value().AccountID) }
	shareAPI.Cookie = shareCookie
	shareAPI.PlaybackAccount = func() (service.P115Account, error) { return accounts.Primary("") }
	shareTransfers := &service.ShareLinkTransferService{Accounts: accounts, Settings: shareTransferSettings, Client: shareAPI.Client}
	httpapi.RegisterShareLinkTransfer(admin, shareTransferSettings, shareTransfers)
	generator := &service.STRMGenerator{Client: shareAPI.Client, Cookie: shareCookie, Root: shareAPI.OutputRoot}
	workflow := service.NewShareWorkflow(shareAPI.Client, generator, shareCookie, automation, shareAPI.OutputRoot, database)
	httpapi.RegisterReshareJobs(admin, database)
	loggedGenerator := &service.LoggedGenerator{Generator: workflow, Logs: generationLogs, Root: shareAPI.OutputRoot}
	shareTasks := &service.ShareTasks{Generator: loggedGenerator, Store: database, Settings: automation, Cookie: shareCookie, AccountCookie: primaryCookie}
	shareTasks.OwnClient = shareAPI.Client
	ed2kShares := service.NewED2KShareService(database, accounts, shareAPI.Client, cloudClient, cloudDownloads, shareTasks, generationLogs)
	ed2kShares.DownloadSettings = cloudDownloadSettings
	httpapi.RegisterED2KShare(admin, ed2kShares)
	downloadOrganize.Shares = shareTasks
	folderMonitors := service.NewFolderMonitorService(database, accounts, shareAPI.Client, shareAPI.OutputRoot, generationLogs)
	folderMonitors.SetSharedSettings(automation.Value)
	folderMonitors.Tasks = shareTasks
	folderMonitors.ReserveWork = organizeEngine.ReserveDirectoryWork
	organizeEngine.OnCompleted = func(ctx context.Context, config service.OrganizeConfig) {
		if err := folderMonitors.NotifyOrganized(ctx, config.AccountID); err != nil && ctx.Err() == nil {
			generationLogs.Append("STRM", "目录监控", "目录监控", "ERROR", "整理完成后安排目录检查失败："+err.Error())
		}
	}
	httpapi.RegisterFolderMonitors(admin, folderMonitors)
	driveSTRM := service.NewDriveSTRMService(database, accounts, shareAPI.Client, shareAPI.OutputRoot)
	embyService.DeepDeleteAccounts, embyService.DeepDeleteDrive = accounts, shareAPI.Client
	driveSTRM.Logs = generationLogs
	driveEvents := service.NewDriveSTRMEvents(driveSTRM, shareAPI.Client)
	driveEvents.Organizer = mediaOrganizer
	mediaOrganizer.EnableLifeEventConsumer()
	httpapi.RegisterDriveSTRM(admin, driveSTRM, driveEvents, shareAPI.BaseURL)
	httpapi.RegisterDrivePlayback(r, accounts, shareAPI.Client, shareAPI.MediaHTTP, generationLogs)
	if err := database.InterruptShareTasks(context.Background()); err != nil {
		log.Fatal(err)
	}
	shareAPI.Workflow = shareTasks
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Reserve the management port before restoring the independently configured Emby listener.
	listener, err := net.Listen("tcp", ":"+httpPort)
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()
	embyProxyLogs := service.NewEmbyProxyLogs(generationLogs)
	playbackStore, err := service.NewSessionStore(filepath.Join(dataDir, "playback-cache.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	playbackCache, err := service.NewSQLitePlaybackCache(ctx, database, playbackStore, accounts, shareAPI.Client, embyProxyLogs)
	if err != nil {
		log.Fatal(err)
	}
	defer playbackCache.Close()
	memberAccountClient := p115.NewAccountClient()
	memberPlayback, err := service.NewMemberPlayback(ctx, database, accounts, embyService, shareAPI.Client, memberAccountClient, p115.NewClient())
	if err != nil {
		log.Fatal(err)
	}
	memberPlayback.PoolSummaryClient = memberAccountClient
	adminAccountClient := p115.NewAccountClient()
	recycle := service.NewP115RecycleService(accounts, adminAccountClient, memberPlayback, generationLogs)
	httpapi.RegisterP115Accounts(admin, accounts, adminAccountClient, p115.NewClient(), p115.NewShareClient(), httpapi.P115AccountServices{Quota: cloudClient, Recycle: recycle})
	playbackCache.Members = memberPlayback
	ed2kRelay, err := service.NewED2KRelayService(ctx, database, memberPlayback, playbackCache, shareAPI.Client, cloudClient, downloadCoordinator)
	if err != nil {
		log.Fatal(err)
	}
	ed2kSTRM, err := service.NewED2KSTRMService(ctx, database, accounts, shareAPI.Client, cloudClient, cloudDownloads, shareAPI.OutputRoot)
	if err != nil {
		log.Fatal(err)
	}
	ed2kSTRM.Playback, ed2kSTRM.Logs = playbackCache, generationLogs
	shareAPI.ED2K = ed2kSTRM
	httpapi.RegisterED2KPlayback(r, ed2kSTRM, shareAPI.MediaHTTP, generationLogs)
	memberPlayback.Cache = playbackCache
	auth.Members = memberPlayback
	identityStore, err := service.NewSessionStore(filepath.Join(dataDir, "emby-playback-identities.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	playbackIdentities, err := service.NewEmbyPlaybackIdentities(identityStore)
	if err != nil {
		log.Fatal(err)
	}
	loadLegacyProxy := func() (string, error) {
		store, err := service.NewSessionStore(filepath.Join(dataDir, "emby-proxy.enc"), secret)
		if err != nil {
			return "", err
		}
		return store.Value(), nil
	}
	embyProxy, err := service.NewEmbyProxy(ctx, database, loadLegacyProxy, accounts, func(config service.EmbyProxyConfig) http.Handler {
		return httpapi.NewEmbyCachedProxyHandler(config, accounts, shareAPI, playbackCache, embyProxyLogs, playbackIdentities)
	}, embyProxyLogs)
	if err != nil {
		log.Fatal(err)
	}
	defer embyProxy.Close()
	memberPlayback.BindProxy(embyProxy)
	secondaries, err := service.NewSecondaryEmbyService(ctx, memberPlayback, embyProxy, port)
	if err != nil {
		log.Fatal(err)
	}
	defer secondaries.Close()
	httpapi.RegisterSecondaryEmby(admin, secondaries)
	httpapi.RegisterMemberPlayback(member, admin, memberPlayback)
	httpapi.RegisterEmbyProxy(admin, embyProxy, memberPlayback)
	httpapi.RegisterPlaybackCache(admin, playbackCache, embyProxy, embyService)
	instantStore, err := service.NewSessionStore(filepath.Join(dataDir, "instant-upload.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	instantUploads, err := service.NewInstantUploads(instantStore, accounts, shareAPI.Client, embyProxyLogs)
	if err != nil {
		log.Fatal(err)
	}
	instantUploads.Playback = playbackCache
	httpapi.RegisterInstantUploads(admin, instantUploads, shareAPI, httpapi.InstantPlaybackUserValidator(embyService, embyProxy, playbackCache))
	memberPlayback.CleanupDeletedUser = func(target model.MemberDeletionTarget) error {
		if err := instantUploads.ForgetDeletedMember(target); err != nil {
			return err
		}
		return playbackCache.ForgetDeletedMember(target)
	}
	shareAPI.Runs = service.NewShareRuns(ctx, shareTasks)
	shareTasks.RetryWake = make(chan struct{}, 1)
	httpapi.RegisterShareTasks(admin, database, shareTasks)
	httpapi.RegisterLogs(admin, generationLogs)
	telegram, err := bot.NewHub(dataDir, secret, shareAPI.Runs, automation)
	if err != nil {
		log.Fatal(err)
	}
	episodeFill := service.NewEpisodeFillService(database, resourceMatcher, ed2kShares)
	if err := episodeFill.EnableShare115(shareAPI.Client, cloudClient, generator, workflow, shareTransfers, secret); err != nil {
		log.Fatal(err)
	}
	episodeFill.ED2KSTRM, episodeFill.CloudDownloads, episodeFill.CloudSettings = ed2kSTRM, cloudDownloads, cloudDownloadSettings
	ed2kRelay.Bind(ed2kShares, ed2kSTRM, cloudDownloads, episodeFill)
	httpapi.RegisterED2KRelay(admin, ed2kRelay)
	httpapi.RegisterEpisodeFill(admin, episodeFill)
	telegram.CloudDownloads = cloudDownloads
	telegram.ED2KSTRM = ed2kSTRM
	telegram.ED2KShare = ed2kShares
	httpapi.RegisterED2KSTRM(admin, ed2kSTRM, shareAPI.BaseURL, telegram.Refresh)
	telegram.ShareTransfers = shareTransfers
	telegram.CloudDownloadSettings = cloudDownloadSettings
	telegram.ShareTransferSettings = shareTransferSettings
	cloudDownloadSettings.OnChange = telegram.Refresh
	shareTransferSettings.OnChange = telegram.Refresh
	telegram.Follows = follows
	telegram.Anime = animeAdmin
	animeAdmin.Notifications = telegram
	telegram.Playback = memberPlayback
	automation.ValidateBot = telegram.ValidateSelection
	telegramMigrationCtx, telegramMigrationCancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = bot.MigrateLegacyBindings(telegramMigrationCtx, telegram.Profiles(), automation, database)
	telegramMigrationCancel()
	if err != nil {
		log.Fatal(err)
	}
	httpapi.RegisterAutomation(admin, automation, func() bool {
		value := automation.Value()
		return value.TelegramEnabled && telegram.ValidateSelection(value.BotID, true) == nil
	}, telegram.Refresh)
	telegram.Logs = generationLogs
	telegram.Notifications = database
	memberPlayback.PoolNotifier = telegram
	memberPlayback.ValidatePoolNotifier = func(id string) error { return telegram.ValidateSelection(id, true) }
	follows.Notifications = telegram
	shareTasks.Notifier, shareTasks.Logs = telegram, generationLogs
	httpapi.RegisterTelegramHub(admin, telegram, generationLogs)
	userConfig, err := service.NewSessionStore(filepath.Join(dataDir, "telegram-user-config.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	userSession, err := service.NewSessionStore(filepath.Join(dataDir, "telegram-user-session.enc"), secret)
	if err != nil {
		log.Fatal(err)
	}
	telegramUser, err := tguser.New(userConfig, userSession)
	if err != nil {
		log.Fatal(err)
	}
	defer telegramUser.Close()
	telegramUser.ObserveSearch = func(event tguser.SearchDiagnostic) {
		level := "INFO"
		if event.Code != "complete" {
			level = "WARNING"
		}
		generationLogs.Append("Telegram", "", "资源搜索", level, fmt.Sprintf("Bot 操作 %s：%s，资源 %d 项、链接 %d 条，耗时 %.2f 秒", event.Kind, event.Code, event.Items, event.Links, event.Elapsed.Seconds()))
	}
	follows.BotSearch = telegramUser
	follows.ShareRuns = shareAPI.Runs
	follows.GenerationSettings = automation
	follows.Logs = generationLogs
	httpapi.RegisterTelegramUser(admin, telegramUser, tmdbService, generationLogs)
	relayInitCtx, cancelRelayInit := context.WithTimeout(context.Background(), 10*time.Second)
	telegramRelay, err := service.NewTelegramRelay(relayInitCtx, database, telegramUser, generationLogs)
	cancelRelayInit()
	if err != nil {
		log.Fatalf("创建 Telegram 频道转发: %v", err)
	}
	httpapi.RegisterTelegramRelay(admin, telegramRelay)
	shareAPI.Register(r, admin)
	if directory := os.Getenv("FRONTEND_DIST"); directory != "" {
		if err := httpapi.RegisterFrontend(r, directory); err != nil {
			log.Fatal(err)
		}
	}
	server := &http.Server{Handler: r, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	var workers sync.WaitGroup
	workers.Add(1)
	go func() { defer workers.Done(); runDatabaseMaintenance(ctx, database, log.Printf) }()
	workers.Add(1)
	go func() { defer workers.Done(); memberPlayback.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); recycle.Run(ctx) }()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := ed2kRelay.Run(ctx); err != nil && ctx.Err() == nil {
			log.Print("ED2K 中转调度停止，请检查数据库状态")
		}
	}()
	workers.Add(1)
	go func() { defer workers.Done(); tmdbImages.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); mikanImages.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); bangumiImages.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); anibtImages.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); gardenImages.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); gyingImages.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); woniuImages.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); embyImages.Run(ctx) }()
	workers.Add(1)
	go func() { defer workers.Done(); shareAPI.Runs.Run() }()
	if os.Getenv("TMDB_API_KEY") != "" {
		workers.Add(1)
		go func() { defer workers.Done(); _ = tmdbService.Run(ctx, embyService.CachedSeriesIDs) }()
	}
	workerErrors := make(chan error, 8)
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := mediaOrganizer.Run(ctx); err != nil {
			select {
			case workerErrors <- err:
			case <-ctx.Done():
			}
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := animeStatusRunner.Run(ctx); err != nil {
			select {
			case workerErrors <- err:
			case <-ctx.Done():
			}
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := animeDiscoveryRunner.Run(ctx); err != nil {
			workerErrors <- err
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := downloadOrganize.Run(ctx); err != nil {
			workerErrors <- err
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := folderMonitors.Run(ctx); err != nil {
			workerErrors <- err
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := driveSTRM.Run(ctx); err != nil {
			select {
			case workerErrors <- err:
			case <-ctx.Done():
			}
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := ed2kSTRM.Run(ctx); err != nil {
			select {
			case workerErrors <- err:
			case <-ctx.Done():
			}
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		ed2kShares.Run(ctx)
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		episodeFill.Run(ctx)
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		driveEvents.Run(ctx)
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := follows.RunChecks(ctx); err != nil {
			workerErrors <- err
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := follows.RunBotJobs(ctx); err != nil {
			workerErrors <- err
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := embyService.Run(ctx); err != nil {
			workerErrors <- err
		}
	}()
	workers.Add(1)
	go func() { defer workers.Done(); embyService.RunMediaRefresh(ctx) }()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := embyService.RunDeepDelete(ctx); err != nil {
			workerErrors <- err
		}
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := shareTasks.Run(ctx); err != nil {
			workerErrors <- err
		}
	}()
	workers.Add(1)
	go func() { defer workers.Done(); workerErrors <- server.Serve(listener) }()
	{
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := telegram.Run(ctx); err != nil {
				workerErrors <- err
			}
		}()
	}
	log.Printf("Cinema115 已启动，监听 :%s", httpPort)
	workers.Add(1)
	go func() {
		defer workers.Done()
		if err := telegramRelay.Run(ctx); err != nil {
			workerErrors <- err
		}
	}()
	select {
	case <-ctx.Done():
	case err := <-workerErrors:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("服务停止: %v", err)
		}
	}
	cancel()
	telegramUser.Close()
	embyProxy.Close()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP 服务退出: %v", err)
		_ = server.Close()
	}
	workers.Wait()
}
func corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Writer.Header().Set("Access-Control-Allow-Origin", "http://localhost:5173")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Origin, Content-Type, Accept, Authorization")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}
