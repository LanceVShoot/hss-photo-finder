package main

// AI tagging of added photos with Claude (same model, prompt and schema as the original library,
// so new photos are searchable the same way).
//
//	GET  /api/tag/status   untagged count, cost estimate, progress
//	POST /api/tag/start
//	POST /api/tag/stop
//
// Each result is saved the moment it arrives (tags.jsonl + added.js), so stopping, closing the
// laptop or unplugging the drive loses at most the photos in flight. Photos whose md5 already has
// tags are never sent again. Spending is tracked per month and stops at the limit in Settings.

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

const (
	tagModel    = "claude-haiku-5-5"
	priceIn     = 0.10 / 1e6 // $ per input token (Haiku 5.5, standard API)
	priceOut    = 0.50 / 1e6 // $ per output token
	estPerPhoto = 0.0007     // ~$0.57 per 1,000 measured on the original library, plus margin
	tagEdge     = 1280       // longest side sent to Claude, as in the original run
	tagWorkers  = 4
)

//go:embed tagspec.json
var tagSpecJSON []byte

var tagSpec struct {
	Schema map[string]any `json:"schema"`
	Prompt string         `json:"prompt"`
}

func init() {
	if err := json.Unmarshal(tagSpecJSON, &tagSpec); err != nil {
		panic(err)
	}
}

type tagRun struct {
	Running   bool    `json:"running"`
	Total     int     `json:"total"`
	Done      int     `json:"done"`
	Failed    int     `json:"failed"`
	SpentRun  float64 `json:"spentRun"`
	LastError string  `json:"lastError,omitempty"`
	Finished  string  `json:"finished,omitempty"`
	cancel    context.CancelFunc
}

var (
	tagMu sync.Mutex
	run   tagRun
)

func taggingBusy() bool {
	tagMu.Lock()
	defer tagMu.Unlock()
	return run.Running
}

func handleTagStatus(w http.ResponseWriter, r *http.Request) {
	libMu.Lock()
	err := L.ensureLoaded()
	n := len(L.untagged())
	libMu.Unlock()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s := loadSettings()
	tagMu.Lock()
	cur := run
	tagMu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	jsonOut(w, map[string]any{"untagged": n, "estimate": float64(n) * estPerPhoto, "hasKey": s.APIKey != "",
		"monthlyCap": s.MonthlyCap, "spentThisMonth": s.Spent, "run": cur})
}

func handleTagStop(w http.ResponseWriter, r *http.Request) {
	tagMu.Lock()
	if run.cancel != nil {
		run.cancel()
	}
	tagMu.Unlock()
	jsonOut(w, okJSON)
}

func handleTagStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method")
		return
	}
	s := loadSettings()
	if s.APIKey == "" {
		fail(w, http.StatusBadRequest, "Add your Claude API key in Settings first.")
		return
	}
	libMu.Lock()
	err := L.ensureLoaded()
	todo := L.untagged()
	libMu.Unlock()
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(todo) == 0 {
		fail(w, http.StatusBadRequest, "Every photo is already tagged.")
		return
	}
	if est := float64(len(todo)) * estPerPhoto; s.Spent+est > s.MonthlyCap {
		fail(w, http.StatusBadRequest, fmt.Sprintf("Tagging %d photos (about $%.2f) would go over your monthly limit of $%.2f ($%.2f used so far). Raise the limit in Settings to continue.",
			len(todo), est, s.MonthlyCap, s.Spent))
		return
	}
	tagMu.Lock()
	if run.Running {
		tagMu.Unlock()
		fail(w, http.StatusConflict, "Tagging is already running.")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run = tagRun{Running: true, Total: len(todo), cancel: cancel}
	tagMu.Unlock()
	go tagAll(ctx, s.APIKey, todo)
	jsonOut(w, okJSON)
}

func tagAll(ctx context.Context, key string, todo []record) {
	client := claudeClient(key)
	jobs := make(chan record)
	var wg sync.WaitGroup
	var stopOnce sync.Once
	stop := func(msg string) {
		stopOnce.Do(func() {
			tagMu.Lock()
			run.LastError = msg
			if run.cancel != nil {
				run.cancel()
			}
			tagMu.Unlock()
		})
	}
	for i := 0; i < tagWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for rec := range jobs {
				tags, usage, err := tagOne(ctx, &client, rec)
				if ctx.Err() != nil {
					return
				}
				cost := float64(usage["input"])*priceIn + float64(usage["output"])*priceOut
				spent := addSpend(cost)
				if err != nil {
					log.Printf("tag %s: %v", str(rec, "p"), err)
					var apiErr *anthropic.Error
					if errors.As(err, &apiErr) && (apiErr.StatusCode == 401 || apiErr.StatusCode == 403 || (apiErr.StatusCode == 400 && strings.Contains(strings.ToLower(apiErr.Error()), "credit"))) {
						stop(friendlyAPIError(err).Error())
					}
					tagMu.Lock()
					run.Failed++
					run.SpentRun += cost
					if run.LastError == "" {
						run.LastError = friendlyAPIError(err).Error()
					}
					tagMu.Unlock()
					continue
				}
				libMu.Lock()
				if err := L.appendTags(str(rec, "md5"), tags, usage); err != nil {
					log.Println("save tags:", err)
				}
				applyTags(rec, tags)
				saveErr := L.saveAdded()
				libMu.Unlock()
				tagMu.Lock()
				run.Done++
				run.SpentRun += cost
				tagMu.Unlock()
				if saveErr != nil {
					stop("Couldn't save to the drive: " + saveErr.Error())
				}
				if s := loadSettings(); spent >= s.MonthlyCap {
					stop(fmt.Sprintf("Stopped at your monthly limit of $%.2f. Raise it in Settings to tag the rest.", s.MonthlyCap))
				}
			}
		}()
	}
feed:
	for _, r := range todo {
		select {
		case jobs <- r:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	tagMu.Lock()
	run.Running = false
	run.cancel = nil
	run.Finished = time.Now().Format(time.RFC3339)
	log.Printf("tagging finished: %d done, %d failed, $%.4f", run.Done, run.Failed, run.SpentRun)
	tagMu.Unlock()
}

// tagOne sends one photo to Claude and returns the parsed tags and token usage.
func tagOne(ctx context.Context, client *anthropic.Client, rec record) (record, map[string]int64, error) {
	usage := map[string]int64{}
	img, info, err := loadPhoto(filepath.Join(photoDir, filepath.FromSlash(str(rec, "p"))))
	if err != nil {
		return nil, usage, err
	}
	jpg, err := encodeJPEG(scaled(img, info, tagEdge), 85)
	if err != nil {
		return nil, usage, err
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	resp, err := client.Messages.New(cctx, anthropic.MessageNewParams{
		Model:     tagModel,
		MaxTokens: 8000,
		OutputConfig: anthropic.OutputConfigParam{
			Effort: anthropic.OutputConfigEffortLow,
			Format: anthropic.JSONOutputFormatParam{Schema: tagSpec.Schema},
		},
		Messages: []anthropic.MessageParam{anthropic.NewUserMessage(
			anthropic.NewImageBlockBase64("image/jpeg", base64.StdEncoding.EncodeToString(jpg)),
			anthropic.NewTextBlock(tagSpec.Prompt),
		)},
	})
	if err != nil {
		return nil, usage, err
	}
	usage["input"], usage["output"] = resp.Usage.InputTokens, resp.Usage.OutputTokens
	if resp.StopReason == anthropic.StopReasonRefusal {
		return nil, usage, errors.New("Claude declined to describe this photo")
	}
	if resp.StopReason == anthropic.StopReasonMaxTokens {
		return nil, usage, errors.New("description was cut off")
	}
	for _, block := range resp.Content {
		if tb, ok := block.AsAny().(anthropic.TextBlock); ok {
			var tags record
			if err := json.Unmarshal([]byte(tb.Text), &tags); err != nil {
				return nil, usage, fmt.Errorf("unreadable answer: %w", err)
			}
			if str(tags, "room") == "" && str(tags, "caption") == "" {
				return nil, usage, errors.New("empty answer")
			}
			return tags, usage, nil
		}
	}
	return nil, usage, errors.New("no answer")
}
