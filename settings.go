package main

// Settings that belong to the person, not the drive: the Claude API key and a monthly spending
// limit. Stored in the computer's per-user settings folder (Windows: %APPDATA%\HSS Photo Finder,
// Mac: ~/Library/Application Support/HSS Photo Finder), never on the USB drive, so a lost or
// shared drive doesn't carry the key. The browser never receives the key back.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

type settings struct {
	APIKey     string  `json:"apiKey,omitempty"`
	MonthlyCap float64 `json:"monthlyCapUSD"`
	SpentMonth string  `json:"spentMonth,omitempty"` // "2026-12"
	Spent      float64 `json:"spentUSD"`
}

const defaultMonthlyCap = 10.0

var setMu sync.Mutex

func settingsPath() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d, _ = os.UserHomeDir()
	}
	return filepath.Join(d, "HSS Photo Finder", "settings.json")
}

func loadSettings() settings {
	s := settings{MonthlyCap: defaultMonthlyCap}
	if b, err := os.ReadFile(settingsPath()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if month := time.Now().Format("2006-01"); s.SpentMonth != month {
		s.SpentMonth, s.Spent = month, 0
	}
	return s
}

func saveSettings(s settings) error {
	p := settingsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", " ")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// addSpend records money spent on tagging and returns the month's total.
func addSpend(usd float64) float64 {
	setMu.Lock()
	defer setMu.Unlock()
	s := loadSettings()
	s.Spent += usd
	_ = saveSettings(s)
	return s.Spent
}

func keyHint(k string) string {
	if len(k) < 8 {
		return ""
	}
	return "…" + k[len(k)-4:]
}

func settingsView(s settings) map[string]any {
	return map[string]any{"hasKey": s.APIKey != "", "keyHint": keyHint(s.APIKey), "monthlyCap": s.MonthlyCap,
		"spentThisMonth": s.Spent, "storedIn": filepath.Dir(settingsPath())}
}

func handleSettings(w http.ResponseWriter, r *http.Request) {
	setMu.Lock()
	defer setMu.Unlock()
	s := loadSettings()
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Cache-Control", "no-store")
		jsonOut(w, settingsView(s))
	case http.MethodPut:
		var req struct {
			APIKey     *string  `json:"apiKey"`
			RemoveKey  bool     `json:"removeKey"`
			MonthlyCap *float64 `json:"monthlyCap"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req) != nil {
			fail(w, http.StatusBadRequest, "bad request")
			return
		}
		if req.APIKey != nil && strings.TrimSpace(*req.APIKey) != "" {
			s.APIKey = strings.TrimSpace(*req.APIKey)
		}
		if req.RemoveKey {
			s.APIKey = ""
		}
		if req.MonthlyCap != nil && *req.MonthlyCap >= 0 {
			s.MonthlyCap = *req.MonthlyCap
		}
		if err := saveSettings(s); err != nil {
			fail(w, http.StatusInternalServerError, "couldn't save settings: "+err.Error())
			return
		}
		jsonOut(w, settingsView(s))
	default:
		fail(w, http.StatusMethodNotAllowed, "method")
	}
}

// handleSettingsTest checks a key (the one typed in, or the saved one) with a free API call.
func handleSettingsTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		APIKey string `json:"apiKey"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req)
	key := strings.TrimSpace(req.APIKey)
	if key == "" {
		key = loadSettings().APIKey
	}
	if key == "" {
		fail(w, http.StatusBadRequest, "No key entered yet.")
		return
	}
	if err := testKey(key); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	jsonOut(w, okJSON)
}

func claudeClient(key string) anthropic.Client {
	return anthropic.NewClient(option.WithAPIKey(key), option.WithMaxRetries(4))
}

func testKey(key string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := claudeClient(key)
	_, err := c.Models.List(ctx, anthropic.ModelListParams{})
	return friendlyAPIError(err)
}

// friendlyAPIError turns API errors into something a non-technical person can act on.
func friendlyAPIError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case 401:
			return errors.New("That key wasn't accepted. Check that it was copied completely.")
		case 403:
			return errors.New("This key isn't allowed to use Claude. Check the key's permissions in your Anthropic account.")
		case 400:
			if strings.Contains(strings.ToLower(apiErr.Error()), "credit") {
				return errors.New("Your Anthropic account is out of credit. Add credit in your Anthropic account, then try again.")
			}
		case 429:
			return errors.New("Claude is busy or your account hit its rate limit. Try again in a few minutes.")
		case 500, 502, 503, 529:
			return errors.New("Claude is temporarily unavailable. Try again in a few minutes.")
		}
		return errors.New("Claude returned an error: " + apiErr.Error())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("Couldn't reach Claude (no internet, or it's very slow).")
	}
	return errors.New("Couldn't reach Claude. Is this computer online?")
}
