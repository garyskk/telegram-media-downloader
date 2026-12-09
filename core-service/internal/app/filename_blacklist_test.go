package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/botnick/telegram-media-downloader/core-service/internal/engine"
	"github.com/botnick/telegram-media-downloader/core-service/internal/telegram"
	"github.com/gotd/td/tg"
)

func TestFilenameBlacklistMatching(t *testing.T) {
	cfg := map[string]any{
		"download": map[string]any{
			"filenameBlacklist": []any{
				"sample",
				"*.apk",
				"promo_?.mp4",
				`re:^ad_[0-9]+\.(mp4|mov)$`,
			},
		},
	}
	for _, tc := range []struct {
		filename string
		want     bool
	}{
		{"My_Sample_Clip.mp4", true},
		{"SAMPLE.jpg", true},
		{"installer.APK", true},
		{"installer.apk.zip", false},
		{"Promo_1.mp4", true},
		{"Promo_12.mp4", false},
		{"AD_42.MOV", true},
		{"not_ad_42.mov", false},
		{"holiday.mp4", false},
		{"", false},
	} {
		if got := filenameBlacklisted(cfg, tc.filename); got != tc.want {
			t.Errorf("filenameBlacklisted(%q) = %t, want %t", tc.filename, got, tc.want)
		}
	}
	if filenameBlacklisted(nil, "sample.mp4") {
		t.Fatal("nil config should not match")
	}
}

func TestFilenameBlacklistConfigAPI(t *testing.T) {
	ctx := context.Background()
	a, err := newConfiguredTestApp(ctx, Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	token, err := a.sessions.Create(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: a.sessions.CookieName(), Value: token})
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, req)
		return rec
	}

	for _, bad := range []string{
		`{"download":{"filenameBlacklist":"not-an-array"}}`,
		`{"download":{"filenameBlacklist":[123]}}`,
		`{"download":{"filenameBlacklist":["re:"]}}`,
		`{"download":{"filenameBlacklist":["re:[unclosed"]}}`,
		`{"download":{"filenameBlacklist":["[unclosed"]}}`,
	} {
		if res := call(http.MethodPost, "/api/config", bad); res.Code != http.StatusBadRequest {
			t.Fatalf("payload %s -> status %d (%s), want 400", bad, res.Code, res.Body.String())
		}
	}

	res := call(http.MethodPost, "/api/config", `{"download":{"filenameBlacklist":["  sample  ","","*.apk","sample","re:^promo_\\d+\\.mp4$"]}}`)
	if res.Code != http.StatusOK {
		t.Fatalf("save valid blacklist -> %d (%s)", res.Code, res.Body.String())
	}

	getRes := call(http.MethodGet, "/api/config", "")
	if getRes.Code != http.StatusOK {
		t.Fatalf("GET /api/config -> %d", getRes.Code)
	}
	var got struct {
		Download struct {
			FilenameBlacklist []string `json:"filenameBlacklist"`
		} `json:"download"`
	}
	if err := json.Unmarshal(getRes.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []string{"sample", "*.apk", `re:^promo_\d+\.mp4$`}
	if len(got.Download.FilenameBlacklist) != len(want) {
		t.Fatalf("got %v, want %v", got.Download.FilenameBlacklist, want)
	}
	for i := range want {
		if got.Download.FilenameBlacklist[i] != want[i] {
			t.Fatalf("got[%d]=%q, want %q", i, got.Download.FilenameBlacklist[i], want[i])
		}
	}

	// Clearing with empty array or null removes stored patterns.
	if res := call(http.MethodPost, "/api/config", `{"download":{"filenameBlacklist":[]}}`); res.Code != http.StatusOK {
		t.Fatalf("clear blacklist -> %d (%s)", res.Code, res.Body.String())
	}
	cfg, err := a.config.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if filenameBlacklisted(cfg, "sample.mp4") {
		t.Fatal("cleared blacklist still matched")
	}
}

func TestMonitorFilterEnforcesFilenameBlacklist(t *testing.T) {
	ctx := context.Background()
	a, err := newConfiguredTestApp(ctx, Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	cfg, err := a.config.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg["download"] = map[string]any{"filenameBlacklist": []any{"sample", "*.apk"}}
	cfg["groups"] = []any{map[string]any{"id": "-1000000000042", "name": "Filtered", "enabled": true, "filters": map[string]any{"files": true, "videos": true}}}
	if err = a.config.Save(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		filename string
		origin   string
		allowed  bool
	}{
		{name: "live blocked substring", filename: "My_Sample_Video.mp4", origin: "live", allowed: false},
		{name: "history blocked glob", filename: "bad.apk", origin: "history", allowed: false},
		{name: "url blocked", filename: "sample.mp4", origin: "url", allowed: false},
		{name: "stories blocked", filename: "bad.apk", origin: "stories", allowed: false},
		{name: "live allowed", filename: "normal_clip.mp4", origin: "live", allowed: true},
		{name: "url allowed", filename: "normal_clip.mp4", origin: "url", allowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := engine.WithOrigin(ctx, tc.origin)
			msg := &tg.Message{
				ID:     12,
				PeerID: &tg.PeerChannel{ChannelID: 42},
				Media: &tg.MessageMediaDocument{
					Document: &tg.Document{
						ID:         123,
						DCID:       2,
						Size:       1024,
						MimeType:   "video/mp4",
						Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: tc.filename}},
					},
				},
			}
			_, allowed, err := a.monitorFilter(c, "one", msg, &tg.Updates{})
			if err != nil || allowed != tc.allowed {
				t.Fatalf("allowed=%t want=%t err=%v", allowed, tc.allowed, err)
			}
		})
	}
}

func TestQueuedWorkRechecksFilenameBlacklist(t *testing.T) {
	ctx := context.Background()
	a, err := newConfiguredTestApp(ctx, Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	cfg, err := a.config.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg["download"] = map[string]any{"filenameBlacklist": []any{"*.apk", "promo"}}
	cfg["groups"] = []any{map[string]any{"id": "-1000000000042", "name": "Filtered", "enabled": true}}
	if err = a.config.Save(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	msg := &tg.Message{
		ID:     12,
		PeerID: &tg.PeerChannel{ChannelID: 42},
		Media: &tg.MessageMediaDocument{
			Document: &tg.Document{
				ID:         123,
				DCID:       2,
				Size:       1024,
				MimeType:   "application/vnd.android.package-archive",
				Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "app.apk"}},
			},
		},
	}
	var downloads atomic.Bool
	transport := mediaTransport(func(context.Context, telegram.Attachment, io.Writer) error {
		downloads.Store(true)
		return errors.New("should not download")
	})

	for _, origin := range []string{"live", "history", "url", "stories"} {
		work := &engine.Work{ID: 1, MessageID: 12, AccountID: "one", GroupID: "-1000000000042", GroupName: "Filtered", Origin: origin}
		if err := a.ingestWork(ctx, work, msg, transport); !errors.Is(err, engine.ErrFiltered) {
			t.Fatalf("%s: err=%v, want ErrFiltered", origin, err)
		}
	}
	if downloads.Load() {
		t.Fatal("blacklisted queued work started downloading")
	}

	// Removing the blacklist allows queued work to proceed to transfer.
	cfg["download"] = map[string]any{"filenameBlacklist": []any{}}
	if err = a.config.Save(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	transferReached := errors.New("transfer reached")
	reachedTransport := mediaTransport(func(context.Context, telegram.Attachment, io.Writer) error { return transferReached })
	work := &engine.Work{ID: 1, MessageID: 12, AccountID: "one", GroupID: "-1000000000042", GroupName: "Filtered", Origin: "live"}
	if err := a.ingestWork(ctx, work, msg, reachedTransport); !errors.Is(err, transferReached) {
		t.Fatalf("after clearing blacklist: err=%v, want transferReached", err)
	}
}

func TestIngestTelegramRejectsFilenameBlacklist(t *testing.T) {
	ctx := context.Background()
	a, err := newConfiguredTestApp(ctx, Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	cfg, err := a.config.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg["download"] = map[string]any{"filenameBlacklist": []any{`re:^blocked_.*\.mp4$`}}
	if err = a.config.Save(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	called := false
	transport := mediaTransport(func(context.Context, telegram.Attachment, io.Writer) error {
		called = true
		return nil
	})
	msg := &tg.Message{
		ID:     99,
		PeerID: &tg.PeerChannel{ChannelID: 42},
		Media: &tg.MessageMediaDocument{
			Document: &tg.Document{
				ID:         999,
				DCID:       2,
				Size:       512,
				MimeType:   "video/mp4",
				Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "BLOCKED_clip.mp4"}},
			},
		},
	}
	record, err := a.IngestTelegram(ctx, msg, "Test", transport)
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("IngestTelegram downloaded a blacklisted file")
	}
	if !record.Skipped || record.SkipReason != "filename_blacklisted" {
		t.Fatalf("unexpected record: %+v", record)
	}
	var outcome, reason string
	if err := a.db.Reader.QueryRow(`SELECT outcome, reason FROM tgdl_processing_attempts WHERE group_id='-1000000000042' AND message_id=99 ORDER BY id DESC LIMIT 1`).Scan(&outcome, &reason); err != nil {
		t.Fatal(err)
	}
	if outcome != "duplicate_skipped" || reason != "filename_blacklisted" {
		t.Fatalf("attempt outcome=%q reason=%q", outcome, reason)
	}
}
