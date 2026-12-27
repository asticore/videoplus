package jellyfin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/asticore/videoplus/internal/auth"
	"github.com/asticore/videoplus/internal/httpx"
)

func (s *service) publicInfo(c *call) error {
	first, err := s.Auth.NeedsSetup(c.r.Context())
	if err != nil {
		return err
	}
	return httpx.JSON(c.w, s.systemInfo(c.r, !first))
}

func (s *service) systemInfo(r *http.Request, ready bool) object {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return object{"LocalAddress": scheme + "://" + r.Host, "ServerName": serverName, "Version": apiVersion, "ProductName": productName,
		"OperatingSystem": "", "Id": s.serverID, "StartupWizardCompleted": ready}
}

func (s *service) info(c *call) error {
	out := s.systemInfo(c.r, true)
	for k, v := range (object{"HasPendingRestart": false, "IsShuttingDown": false, "SupportsLibraryMonitor": false, "WebSocketPortNumber": 0,
		"CompletedInstallations": []any{}, "CanSelfRestart": false, "CanLaunchWebBrowser": false, "HasUpdateAvailable": false, "CastReceiverApplications": []any{}}) {
		out[k] = v
	}
	return httpx.JSON(c.w, out)
}

// device names an app for the lists of signed-in devices and keys.
func device(h map[string]string) string {
	app, on := h["client"], h["device"]
	switch {
	case app == "" && on == "":
		return "Jellyfin app"
	case app == "" || on == "":
		return app + on
	}
	return app + " on " + on
}

func (s *service) login(c *call) error {
	var in struct{ Username, Pw string }
	if err := c.body(&in); err != nil {
		return err
	}
	var out auth.Login
	err := s.core(c.r.Context(), c.r, "", "POST", "/api/auth/login", auth.Credentials{Name: in.Username, Password: in.Pw, Device: device(header(c.r))}, &out)
	if err != nil {
		return err
	}
	return s.welcome(c, out.User, out.Token)
}

func (s *service) welcome(c *call, u auth.User, token string) error {
	s.remember(address(c.r), token)
	h, now := header(c.r), stamp(time.Now().UnixMilli())
	return httpx.JSON(c.w, object{"AccessToken": token, "ServerId": s.serverID, "User": s.userDto(u), "SessionInfo": object{
		"Id": short(token), "UserId": s.id(idUser, u.ID), "UserName": u.Name, "Client": h["client"], "DeviceName": h["device"], "DeviceId": h["deviceid"],
		"ApplicationVersion": h["version"], "ServerId": s.serverID, "LastActivityDate": now, "LastPlaybackCheckIn": now, "IsActive": true,
		"PlayableMediaTypes": []string{"Video"}, "SupportedCommands": []any{}, "AdditionalUsers": []any{}, "SupportsMediaControl": false,
		"SupportsRemoteControl": false, "HasCustomDeviceName": false,
	}})
}

func (s *service) userDto(u auth.User) object {
	const provider = "Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider"
	return object{"Name": u.Name, "ServerId": s.serverID, "Id": s.id(idUser, u.ID), "HasPassword": true, "HasConfiguredPassword": true, "HasConfiguredEasyPassword": false,
		"EnableAutoLogin": false,
		"Configuration": object{"PlayDefaultAudioTrack": true, "SubtitleLanguagePreference": "", "DisplayMissingEpisodes": false, "GroupedFolders": []any{},
			"SubtitleMode": "Default", "DisplayCollectionsView": false, "EnableLocalPassword": false, "OrderedViews": []any{}, "LatestItemsExcludes": []any{},
			"MyMediaExcludes": []any{}, "HidePlayedInLatest": true, "RememberAudioSelections": true, "RememberSubtitleSelections": true, "EnableNextEpisodeAutoPlay": true},
		// Apps hide what a person may not do. The server is managed in the web app.
		"Policy": object{"IsAdministrator": false, "IsHidden": true, "IsDisabled": false, "EnableUserPreferenceAccess": true, "EnableRemoteControlOfOtherUsers": false,
			"EnableSharedDeviceControl": false, "EnableRemoteAccess": true, "EnableLiveTvManagement": false, "EnableLiveTvAccess": false, "EnableMediaPlayback": true,
			"EnableAudioPlaybackTranscoding": true, "EnableVideoPlaybackTranscoding": true, "EnablePlaybackRemuxing": true, "ForceRemoteSourceTranscoding": false,
			"EnableContentDeletion": false, "EnableContentDeletionFromFolders": []any{}, "EnableContentDownloading": true, "EnableSyncTranscoding": false,
			"EnableMediaConversion": false, "EnabledDevices": []any{}, "EnableAllDevices": true, "EnabledChannels": []any{}, "EnableAllChannels": false,
			"EnabledFolders": []any{}, "EnableAllFolders": true, "InvalidLoginAttemptCount": 0, "LoginAttemptsBeforeLockout": -1, "MaxActiveSessions": 0,
			"EnablePublicSharing": false, "BlockedTags": []any{}, "AllowedTags": []any{}, "AccessSchedules": []any{}, "BlockUnratedItems": []any{},
			"RemoteClientBitrateLimit": 0, "AuthenticationProviderId": provider,
			"PasswordResetProviderId": "Jellyfin.Server.Implementations.Users.DefaultPasswordResetProvider", "SyncPlayAccess": "None"},
	}
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func (s *service) logout(c *call) error {
	ctx := c.r.Context()
	s.mu.Lock()
	for addr, list := range s.recent {
		for i, t := range list {
			if t == c.token {
				s.recent[addr] = append(list[:i:i], list[i+1:]...)
				break
			}
		}
	}
	s.mu.Unlock()
	var key int64
	err := s.DB.QueryRowContext(ctx, `SELECT key_id FROM jellyfin_keys WHERE token_hash = ?`, hashToken(c.token)).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.core(ctx, c.r, c.token, "POST", "/api/auth/logout", nil, nil)
	} else if err == nil {
		err = s.core(ctx, c.r, c.token, "DELETE", fmt.Sprintf("/api/me/keys/%d", key), nil, nil)
	}
	if err != nil {
		return err
	}
	return done(c)
}

// code is a sign-in started on a device where typing is hard. Someone who is
// already signed in enters the short code to let the device in.
type code struct {
	secret, digits string
	head           map[string]string
	made           time.Time
	token          string // set once approved
	user           auth.User
}

const codeLife = 10 * time.Minute

// pending finds a code that is still valid. Call it with the lock held.
func (s *service) pending(match func(*code) bool) *code {
	for secret, x := range s.codes {
		if time.Since(x.made) > codeLife {
			delete(s.codes, secret)
		} else if match(x) {
			return x
		}
	}
	return nil
}

func (s *service) codeDto(x *code) object {
	return object{"Authenticated": x.token != "", "Secret": x.secret, "Code": x.digits, "DeviceId": x.head["deviceid"], "DeviceName": x.head["device"],
		"AppName": x.head["client"], "AppVersion": x.head["version"], "DateAdded": stamp(x.made.UnixMilli())}
}

func (s *service) newCode(c *call) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending(func(*code) bool { return false }) // drops the old ones
	if len(s.codes) >= 100 {
		return httpx.TooMany("Too many devices are signing in. Try again in 10 minutes.")
	}
	x := &code{secret: rand.Text() + rand.Text(), head: header(c.r), made: time.Now()}
	for x.digits == "" || s.pending(func(o *code) bool { return o.digits == x.digits }) != nil {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return err
		}
		x.digits = fmt.Sprintf("%06d", n)
	}
	s.codes[x.secret] = x
	return httpx.JSON(c.w, s.codeDto(x))
}

var errCode = httpx.NotFound("That code is not right, or it has run out. Start again on the device to get a new one.")

func (s *service) codeState(c *call) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	secret := c.get("secret")
	x := s.pending(func(x *code) bool { return x.secret == secret })
	if x == nil {
		return errCode
	}
	return httpx.JSON(c.w, s.codeDto(x))
}

func (s *service) loginWithCode(c *call) error {
	var in struct{ Secret string }
	if err := c.body(&in); err != nil {
		return err
	}
	s.mu.Lock()
	x := s.pending(func(x *code) bool { return x.secret == in.Secret && x.token != "" })
	if x != nil {
		delete(s.codes, x.secret)
	}
	s.mu.Unlock()
	if x == nil {
		return httpx.Unauthorized("That code has not been approved.")
	}
	return s.welcome(c, x.user, x.token)
}

func (s *service) approveCode(c *call) error {
	if _, err := s.approve(c.r.Context(), c.r, c.user, "Bearer "+c.token, "", c.get("code")); err != nil {
		return err
	}
	return httpx.JSON(c.w, true)
}

// approve gives the waiting device an API key of its own, which the person can
// see and delete on their account page.
func (s *service) approve(ctx context.Context, from *http.Request, u auth.User, authorization, cookie, digits string) (Device, error) {
	digits = strings.Join(strings.Fields(digits), "")
	s.mu.Lock()
	x := s.pending(func(x *code) bool { return x.digits == digits && x.token == "" })
	s.mu.Unlock()
	if x == nil {
		return Device{}, errCode
	}
	var key auth.APIKey
	token, _ := strings.CutPrefix(authorization, "Bearer ")
	if token == "" {
		token = cookie
	}
	if err := s.core(ctx, from, token, "POST", "/api/me/keys", auth.KeyInput{Name: device(x.head)}, &key); err != nil {
		return Device{}, err
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO jellyfin_keys (token_hash, key_id) VALUES (?, ?)`, hashToken(key.Key), key.ID); err != nil {
		return Device{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	x.token, x.user = key.Key, u
	return x.describe(), nil
}

// Device is an app that is waiting to be let in.
type Device struct {
	App    string `json:"app"`
	Device string `json:"device"`
}

type CodeInput struct {
	Code string `json:"code"`
}

func (x *code) describe() Device { return Device{x.head["client"], x.head["device"]} }

func (s *service) webRoutes() []httpx.Route {
	return []httpx.Route{
		{Method: "GET", Path: "/api/jellyfin/codes/{code}", Access: httpx.User, Summary: "The phone or TV app that shows this sign-in code", Resp: Device{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			s.mu.Lock()
			x := s.pending(func(x *code) bool { return x.digits == r.PathValue("code") && x.token == "" })
			s.mu.Unlock()
			if x == nil {
				return errCode
			}
			return httpx.JSON(w, x.describe())
		}},
		{Method: "POST", Path: "/api/jellyfin/codes", Access: httpx.User, Summary: "Sign in the app that shows this code, as you", Req: CodeInput{}, Resp: Device{}, Handle: func(w http.ResponseWriter, r *http.Request) error {
			var in CodeInput
			if err := httpx.Body(w, r, &in); err != nil {
				return err
			}
			// The core accepts a session token the same way from a cookie or a header.
			cookie := r.Header.Get("X-Api-Key")
			if k, err := r.Cookie("videoplus_session"); err == nil && cookie == "" {
				cookie = k.Value
			}
			d, err := s.approve(r.Context(), r, auth.From(r.Context()), r.Header.Get("Authorization"), cookie, in.Code)
			if err != nil {
				return err
			}
			return httpx.JSON(w, d)
		}},
	}
}

func (s *service) prefs(c *call) error {
	out := object{"Id": c.path[0], "SortBy": "SortName", "RememberIndexing": false, "PrimaryImageHeight": 250, "PrimaryImageWidth": 250, "CustomPrefs": object{},
		"ScrollDirection": "Horizontal", "ShowBackdrop": true, "RememberSorting": false, "SortOrder": "Ascending", "ShowSidebar": false, "Client": c.get("client")}
	var raw string
	err := s.DB.QueryRowContext(c.r.Context(), `SELECT value FROM jellyfin_prefs WHERE user_id = ? AND client = ? AND id = ?`, c.user.ID, c.get("client"), c.path[0]).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &out)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return httpx.JSON(c.w, out)
}

func (s *service) savePrefs(c *call) error {
	in := object{}
	if err := c.body(&in); err != nil {
		return err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if len(raw) > 64<<10 || len(c.path[0])+len(c.get("client")) > 200 {
		return httpx.BadRequest("Those settings are too large.")
	}
	ctx := c.r.Context()
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO jellyfin_prefs (user_id, client, id, value) VALUES (?, ?, ?, ?) ON CONFLICT DO UPDATE SET value = excluded.value`,
		c.user.ID, c.get("client"), c.path[0], string(raw)); err != nil {
		return err
	}
	// Apps use a handful of ids. This keeps a faulty one from filling the disk.
	_, err = s.DB.ExecContext(ctx, `DELETE FROM jellyfin_prefs WHERE user_id = ?1 AND (client, id) NOT IN (SELECT client, id FROM jellyfin_prefs WHERE user_id = ?1 ORDER BY id = ?2 DESC LIMIT 500)`, c.user.ID, c.path[0])
	if err != nil {
		return err
	}
	return done(c)
}
