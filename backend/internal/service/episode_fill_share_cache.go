package service

import (
	"container/list"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/singleflight"
	"strm115/backend/internal/client/p115"
)

const (
	fillShareCacheLimit = 512
	fillSharePageLimit  = 24
	fillShareDepth      = 3
)

type fillShareClient interface {
	ShareLister
	ed2kSharePublishRootReader
	CreateDirectory(context.Context, string, string, string) (string, error)
	ReceiveShare(context.Context, *p115.ShareInfo, []string, string, string) error
	SendShare(context.Context, []string, string) (*p115.ShareInfo, error)
	ConfigureShare(context.Context, *p115.ShareInfo, string, string) error
	VerifyShareConfiguration(context.Context, *p115.ShareInfo, string, string) error
	DeleteDirectory(context.Context, string, string) error
}
type fillShareService struct {
	accounts  *P115Accounts
	client    fillShareClient
	gate      *p115.CloudClient
	generator *STRMGenerator
	transfers *ShareLinkTransferService
	cipher    cipher.AEAD
	cache     fillShareCache
}

// 启动时复用同一分享客户端、主账号和离线请求门控。普通分享读取也可填充补集缓存。
func (s *EpisodeFillService) EnableShare115(client *p115.ShareClient, cloud *p115.CloudClient, gen *STRMGenerator, workflow *ShareWorkflow, transfer *ShareLinkTransferService, secret string) error {
	if client == nil || cloud == nil || gen == nil || secret == "" {
		return errors.New("分享补集依赖未就绪")
	}
	key := sha256.Sum256([]byte("cinema115/episode-fill/share115\x00" + secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	f := &fillShareService{accounts: s.shares.accounts, client: client, gate: cloud, generator: gen, transfers: transfer, cipher: aead}
	s.share115 = f
	s.shares.shares.openFillLink = f.unseal
	observer := &fillShareObserver{ShareClient: client, fill: f}
	gen.Client = observer
	if workflow != nil {
		workflow.Client = observer
	}
	if transfer != nil {
		transfer.Client = observer
	}
	return nil
}

// 预览、持久化任务均只保留密文，绑定所选文件的身份；目录快照本身不入库。
func (f *fillShareService) seal(raw, id string) (string, error) {
	nonce := make([]byte, f.cipher.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(f.cipher.Seal(nonce, nonce, []byte(raw), []byte(id))), nil
}
func (f *fillShareService) open(value, id string) (*p115.ShareInfo, error) {
	raw, err := f.unseal(value, id)
	if err != nil {
		return nil, err
	}
	return p115.ParseShareURL(string(raw))
}
func (f *fillShareService) unseal(value, id string) ([]byte, error) {
	data, err := base64.RawURLEncoding.DecodeString(value)
	n := f.cipher.NonceSize()
	if err != nil || len(data) <= n {
		return nil, errors.New("分享参数无效")
	}
	return f.cipher.Open(nil, data[:n], data[n:], []byte(id))
}

func fillCacheKey(a P115Account, v *p115.ShareInfo) string {
	return DirectLinkKey(a.ID, a.UID, ed2kShareCredentialScope(a), v.Code, DirectLinkKey(v.Password))
}

type fillShareCache struct {
	mu      sync.Mutex
	lru     list.List
	entries map[string]*list.Element
	flights singleflight.Group
	seq     atomic.Uint64
}

type fillShareEntry struct {
	key        string
	expired    bool
	generation uint64
	retryOrder uint64
	pages      map[generationSnapshotPageKey]*p115.SharePage
}

func (c *fillShareCache) get(key string) fillShareEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.entries[key]; el != nil {
		c.lru.MoveToFront(el)
		return el.Value.(fillShareEntry)
	}
	return fillShareEntry{key: key}
}

func (c *fillShareCache) put(key string, k generationSnapshotPageKey, page *p115.SharePage, err error) {
	c.putAt(key, k, page, err, c.seq.Load())
}

// 页与文件切片发布后不再修改，读取者无需持锁扫描。未知结果和限流不改变缓存。
func (c *fillShareCache) putAt(key string, k generationSnapshotPageKey, page *p115.SharePage, err error, gen uint64) {
	expired := errors.Is(err, p115.ErrShareExpired)
	retry := errors.Is(err, p115.ErrShareUnderReview) || errors.Is(err, p115.ErrShareSnapshotPending) || page != nil && page.UnderReview
	if k.CID == "" {
		k.CID = "0"
	}
	var cp p115.SharePage
	if !expired && !retry {
		if err != nil || page == nil || page.Offset != k.Offset || len(page.Files) > 1000 || page.Count < k.Offset+len(page.Files) || len(page.Files) == 0 && page.Count > k.Offset {
			return
		}
		cp = *page
		cp.Files = slices.Clone(page.Files)
		for i, file := range cp.Files {
			if len(file.Name) > 1024 || len(file.ID) > 20 || len(file.SHA1) > 40 {
				return
			}
			cp.Files[i].Thumbnail, cp.Files[i].PickCode = "", ""
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*list.Element)
	}
	el := c.entries[key]
	var old fillShareEntry
	if el != nil {
		old = el.Value.(fillShareEntry)
		if old.expired {
			return
		}
	}
	v := fillShareEntry{key: key, expired: expired, generation: old.generation}
	if retry || expired {
		v.generation = c.seq.Add(1)
		if !expired {
			v.retryOrder = v.generation
		}
	} else {
		// 仅比较该分享的作废代次。重新读取成功后也保留代次，拒绝更早发出的迟到响应。
		if old.generation > gen {
			return
		}
		// 旧的子页或后续分页不能解除暂不可用状态，必须先重新读取根目录首页。
		if old.retryOrder != 0 && (k.CID != "0" || k.Offset != 0) {
			return
		}
		if old.pages[k] != nil || len(old.pages) >= fillSharePageLimit {
			return
		}
		if old.pages != nil {
			v.pages = maps.Clone(old.pages)
		} else {
			v.pages = make(map[generationSnapshotPageKey]*p115.SharePage)
		}
		// 分享扫描页扩大到 1000 条，补集缓存仍以每 100 条占一页计算容量。
		for start := 0; ; start += 100 {
			part := cp
			part.Offset += start
			part.Files = cp.Files[start:min(start+100, len(cp.Files))]
			k.Offset = part.Offset
			v.pages[k] = &part
			if start+100 >= len(cp.Files) || len(v.pages) >= fillSharePageLimit {
				break
			}
		}
	}
	if el != nil {
		el.Value = v
		c.lru.MoveToFront(el)
		return
	}
	c.entries[key] = c.lru.PushFront(v)
	if c.lru.Len() > fillShareCacheLimit {
		last := c.lru.Back()
		delete(c.entries, last.Value.(fillShareEntry).key)
		c.lru.Remove(last)
	}
}

type fillShareLeaf struct {
	p115.ShareFile
	parent    string
	owner     string
	ancestors [fillShareDepth]string // 仅保留在本次视图中，按根到叶顺序排列。
}
type fillShareView struct {
	leaves     []fillShareLeaf
	next       generationSnapshotPageKey
	incomplete bool
}

// 只沿本分享根目录可达的子目录读取，部分分页可续查，但不能当成完整的否定结论。
func (v fillShareEntry) view() fillShareView {
	var out fillShareView
	if v.expired {
		return out
	}
	type dir struct {
		cid       string
		depth     int
		ancestors [fillShareDepth]string
	}
	q := []dir{{cid: "0"}}
	visited := map[string]bool{"0": true}
	for len(q) > 0 {
		d := q[0]
		q = q[1:]
		count := -1
		for offset := 0; ; {
			key := generationSnapshotPageKey{CID: d.cid, Offset: offset}
			p := v.pages[key]
			if p == nil {
				if out.next.CID == "" && len(v.pages) < fillSharePageLimit {
					out.next = key
				}
				out.incomplete = true
				break
			}
			if count >= 0 && count != p.Count {
				out.incomplete = true
				break
			}
			count = p.Count
			for _, file := range p.Files {
				if file.Directory {
					if d.depth >= fillShareDepth || visited[file.ID] {
						out.incomplete = true
						continue
					}
					visited[file.ID] = true
					child := dir{cid: file.ID, depth: d.depth + 1, ancestors: d.ancestors}
					child.ancestors[d.depth] = file.Name
					q = append(q, child)
				} else {
					owner := v.pages[generationSnapshotPageKey{CID: "0"}].OwnerID
					if p.OwnerID != "" && p.OwnerID != owner {
						owner = ""
					}
					out.leaves = append(out.leaves, fillShareLeaf{ShareFile: file, parent: d.cid, owner: owner, ancestors: d.ancestors})
				}
			}
			offset += len(p.Files)
			if offset >= count {
				break
			}
		}
	}
	return out
}

func (f *fillShareService) fetchPage(ctx context.Context, a P115Account, share *p115.ShareInfo, k generationSnapshotPageKey) (int, error) {
	key := fillCacheKey(a, share)
	used := 0
	_, err, _ := f.cache.flights.Do(fmt.Sprintf("%s/%s/%d", key, k.CID, k.Offset), func() (any, error) {
		cached := f.cache.get(key)
		if cached.expired {
			return nil, p115.ErrShareExpired
		}
		if cached.pages[k] != nil {
			return nil, nil
		}
		current, err := f.accounts.CloudDownloadPrimary(a.ID)
		if err != nil || ed2kShareCredentialScope(current) != ed2kShareCredentialScope(a) {
			return nil, fillError("config_changed", "主账号已变化，请重新预览")
		}
		call := p115.WithRequestTiming(f.gate.WithRequestGate(ctx), func(t p115.RequestTiming) { used += t.Requests })
		page, err := f.client.List(call, share, k.CID, k.Offset, a.Cookie)
		if err == nil && page != nil && page.UnderReview {
			err = p115.ErrShareUnderReview
		}
		f.cache.putAt(key, k, page, err, cached.generation)
		if err == nil && f.cache.get(key).pages[k] == nil {
			err = errors.New("分享分页不完整或超出缓存上限")
		}
		return nil, err
	})
	return used, err
}

type fillShareObserver struct {
	*p115.ShareClient
	fill *fillShareService
}

func (o *fillShareObserver) observe(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string, page *p115.SharePage, err error, gen uint64) {
	if share == nil || cookie == "" {
		return
	}
	cfg, _ := ctx.Value(automationContextKey{}).(AutomationSettings)
	a, e := o.fill.accounts.CloudDownloadPrimary(cfg.AccountID)
	if e != nil || cookie != a.Cookie {
		return
	}
	o.fill.cache.putAt(fillCacheKey(a, share), generationSnapshotPageKey{CID: cid, Offset: offset}, page, err, gen)
}
func (o *fillShareObserver) List(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
	gen := o.fill.cache.seq.Load()
	page, err := o.ShareClient.List(ctx, share, cid, offset, cookie)
	o.observe(ctx, share, cid, offset, cookie, page, err, gen)
	return page, err
}
func (o *fillShareObserver) ListForTransfer(ctx context.Context, share *p115.ShareInfo, cid string, offset int, cookie string) (*p115.SharePage, error) {
	gen := o.fill.cache.seq.Load()
	page, err := o.ShareClient.ListForTransfer(ctx, share, cid, offset, cookie)
	o.observe(ctx, share, cid, offset, cookie, page, err, gen)
	return page, err
}
func (o *fillShareObserver) ReceiveShare(ctx context.Context, share *p115.ShareInfo, ids []string, cid, cookie string) error {
	gen := o.fill.cache.seq.Load()
	err := o.ShareClient.ReceiveShare(ctx, share, ids, cid, cookie)
	if errors.Is(err, p115.ErrShareExpired) {
		o.observe(ctx, share, "0", 0, cookie, nil, err, gen)
	}
	return err
}
