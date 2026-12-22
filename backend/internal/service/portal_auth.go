package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/golang-jwt/jwt/v5"
	"net/http"
	"strings"
	"strm115/backend/internal/client/emby"
	"strm115/backend/internal/model"
	"strm115/backend/internal/storage"
	"time"
)

var ErrLogin = errors.New("Emby 账号或密码不正确，或账号已停用")
var ErrAuthBusy = errors.New("登录操作繁忙，请稍后重试")
var ErrAuthUnavailable = errors.New("登录状态暂时无法验证，请稍后重试")
var ErrUserInput = errors.New("用户配置无效")

const PortalSessionLifetime = 7 * 24 * time.Hour
const portalSessionMaxLifetime = 30 * 24 * time.Hour
const portalRenewalWindow = 24 * time.Hour

type PortalAuth struct {
	Members                          *MemberPlaybackService
	DB                               *storage.Store
	adminName, adminPassword, secret string
}
type portalClaims struct {
	BoundEmbyID    string `json:"boundEmbyId,omitempty"`
	BindingVersion int64  `json:"bindingVersion,omitempty"`
	Role           string `json:"role"`
	Version        int64  `json:"version"`
	jwt.RegisteredClaims
}

func NewPortalAuth(db *storage.Store, name, password, secret string) *PortalAuth {
	return &PortalAuth{DB: db, adminName: name, adminPassword: password, secret: secret}
}
func equalSecret(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}
func embyProfileID(server, id string) string {
	v := sha256.Sum256([]byte(server + "\x00" + id))
	return hex.EncodeToString(v[:])
}
func (a *PortalAuth) sign(u model.PortalUser) (string, model.PortalUser, error) {
	now := time.Now()
	token, err := a.signSession(u, now, now)
	return token, u, err
}
func (a *PortalAuth) signSession(u model.PortalUser, started, now time.Time) (string, error) {
	expires := now.Add(PortalSessionLifetime)
	if limit := started.Add(portalSessionMaxLifetime); expires.After(limit) {
		expires = limit
	}
	// IssuedAt records the original password login, including after renewal.
	claims := portalClaims{BoundEmbyID: u.BoundEmbyID, BindingVersion: u.BindingVersion, Role: u.Role, Version: u.TokenVersion, RegisteredClaims: jwt.RegisteredClaims{Subject: u.ID, Issuer: "cinema115-portal", IssuedAt: jwt.NewNumericDate(started), ExpiresAt: jwt.NewNumericDate(expires)}}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(a.secret))
}
func (a *PortalAuth) LoginAdmin(ctx context.Context, name, password string) (string, model.PortalUser, error) {
	if !equalSecret(name, a.adminName) || !equalSecret(password, a.adminPassword) {
		return "", model.PortalUser{}, ErrLogin
	}
	return a.sign(model.PortalUser{ID: "admin", Username: a.adminName, Role: "admin"})
}
func (a *PortalAuth) Login(ctx context.Context, name, password string) (string, model.PortalUser, error) {
	if a.Members == nil || strings.TrimSpace(name) == "" || len(name) > 128 || len(password) > 128 || password == "" {
		return "", model.PortalUser{}, ErrLogin
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c := a.Members.emby.snapshot()
	if c.ServerID == "" || c.APIKey == "" {
		return "", model.PortalUser{}, ErrLogin
	}
	remote, ok := a.Members.NewEmby(c.URL, c.APIKey).(embyAuthenticator)
	if !ok {
		return "", model.PortalUser{}, ErrLogin
	}
	user, server, err := remote.AuthenticateUser(ctx, name, password)
	if err != nil || server != c.ServerID || !validPortalAccount(user, user.ID) {
		return "", model.PortalUser{}, ErrLogin
	}
	current := a.Members.emby.snapshot()
	if current.ServerID != c.ServerID || current.URL != c.URL {
		return "", model.PortalUser{}, ErrLogin
	}
	if b := a.Members.binding(embyProfileID(c.ServerID, user.ID)); b.MemberID != "" {
		if !b.LoginAllowed {
			return "", model.PortalUser{}, ErrLogin
		}
		u, err := a.Members.portalUser(ctx, b.MemberID)
		if err != nil || !a.Members.validBoundLogin(u, user.ID, b.UpdatedAt) {
			return "", model.PortalUser{}, ErrLogin
		}
		u.BoundEmbyID, u.BindingVersion = user.ID, b.UpdatedAt
		return a.sign(u)
	}
	u, err := a.Members.ObserveUser(ctx, c, user)
	if err != nil {
		return "", model.PortalUser{}, err
	}
	if r := a.Members.record(u.ID); r.PlaybackOnly || !r.Provisioned {
		return "", model.PortalUser{}, ErrLogin
	}
	return a.sign(u)
}
func (a *PortalAuth) Authenticate(ctx context.Context, value string) (model.PortalUser, error) {
	u, _, err := a.authenticate(ctx, value)
	return u, err
}

// Session renews only a still-valid, freshly verified login near its expiry.
// The existing /auth/me probe handles renewal without extra network requests.
func (a *PortalAuth) Session(ctx context.Context, value string) (model.PortalUser, string, error) {
	u, claims, err := a.authenticate(ctx, value)
	if err != nil {
		return u, "", err
	}
	now := time.Now()
	if !now.Before(claims.ExpiresAt.Time) {
		return model.PortalUser{}, "", ErrLogin
	}
	if claims.ExpiresAt.Sub(now) > portalRenewalWindow || !claims.ExpiresAt.Before(claims.IssuedAt.Add(portalSessionMaxLifetime)) {
		return u, "", nil
	}
	token, err := a.signSession(u, claims.IssuedAt.Time, now)
	return u, token, err
}

func (a *PortalAuth) authenticate(ctx context.Context, value string) (model.PortalUser, *portalClaims, error) {
	var claims portalClaims
	token, err := jwt.ParseWithClaims(value, &claims, func(t *jwt.Token) (any, error) { return []byte(a.secret), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithIssuer("cinema115-portal"))
	if err != nil || !token.Valid || claims.IssuedAt == nil || time.Since(claims.IssuedAt.Time) >= portalSessionMaxLifetime {
		return model.PortalUser{}, nil, ErrLogin
	}
	if claims.Subject == "admin" && claims.Role == "admin" {
		return model.PortalUser{ID: "admin", Username: a.adminName, Role: "admin"}, &claims, nil
	}
	if claims.Role != "user" || claims.Version < 1 || a.Members == nil {
		return model.PortalUser{}, nil, ErrLogin
	}
	u, err := a.Members.portalUser(ctx, claims.Subject)
	if err != nil {
		return model.PortalUser{}, nil, err
	}
	if u.TokenVersion != claims.Version {
		return model.PortalUser{}, nil, ErrLogin
	}
	if claims.BoundEmbyID != "" {
		c := a.Members.emby.snapshot()
		if c.ServerID != u.ServerID || !a.Members.validBoundLogin(u, claims.BoundEmbyID, claims.BindingVersion) {
			return model.PortalUser{}, nil, ErrLogin
		}
		check, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		remote, err := a.Members.NewEmby(c.URL, c.APIKey).ManagedUser(check, claims.BoundEmbyID)
		if !a.Members.validBoundLogin(u, claims.BoundEmbyID, claims.BindingVersion) {
			return model.PortalUser{}, nil, ErrLogin
		}
		if err != nil {
			var status *emby.HTTPError
			if !errors.As(err, &status) || status.StatusCode != http.StatusNotFound {
				return model.PortalUser{}, nil, ErrAuthUnavailable
			}
			return model.PortalUser{}, nil, ErrLogin
		}
		if !validPortalAccount(remote, claims.BoundEmbyID) {
			return model.PortalUser{}, nil, ErrLogin
		}
		u.BoundEmbyID, u.BindingVersion = claims.BoundEmbyID, claims.BindingVersion
	}
	return u, &claims, nil
}
func validPortalAccount(remote emby.ManagedUser, id string) bool {
	return id != "" && remote.ID == id && remote.Policy["IsDisabled"] != true && remote.Policy["IsAdministrator"] != true && !reservedEmbyName(remote.Name)
}

func (s *MemberPlaybackService) validBoundLogin(u model.PortalUser, actual string, version int64) bool {
	id := embyProfileID(u.ServerID, actual)
	c := s.emby.snapshot()
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, r := s.bindings[id], s.records[u.ID]
	return c.ServerID == u.ServerID && r.ServerID == u.ServerID && r.EmbyURL == c.URL && r.Provisioned && !r.PlaybackOnly && !r.Administrator && !s.deleting[id] && !s.deleting[u.ID] && b.MemberID == u.ID && b.LoginAllowed && b.UpdatedAt == version
}

func (a *PortalAuth) Register(ctx context.Context, name, password, code string) (model.PortalUser, error) {
	if a.Members == nil {
		return model.PortalUser{}, fmt.Errorf("%w：请先配置 Emby", ErrUserInput)
	}
	hash, err := inviteHash(code)
	if err != nil {
		return model.PortalUser{}, err
	}
	return a.Members.RegisterInvited(ctx, hash, strings.TrimSpace(name), password)
}
