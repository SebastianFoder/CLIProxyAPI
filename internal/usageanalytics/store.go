// Package usageanalytics stores local model usage rollups.
package usageanalytics

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
	"go.etcd.io/bbolt"
)

var rollupBucket = []byte("model-effort-v1")

// Row contains totals for a provider, model and reasoning effort.
type Row struct {
	Provider          string    `json:"provider"`
	Model             string    `json:"model"`
	Effort            string    `json:"effort"`
	FirstRecordedAt   time.Time `json:"first_recorded_at"`
	Requests          int64     `json:"requests"`
	InputTokens       int64     `json:"input_tokens"`
	OutputTokens      int64     `json:"output_tokens"`
	CachedInputTokens int64     `json:"cached_input_tokens"`
	ReasoningTokens   int64     `json:"reasoning_tokens"`
	TotalTokens       int64     `json:"total_tokens"`
	EstimatedUSD      float64   `json:"estimated_usd"`
	PricedRequests    int64     `json:"priced_requests"`
	UnpricedRequests  int64     `json:"unpriced_requests"`
}

// Store opens the rollup database lazily, so disabled installations need no file.
type Store struct {
	authDir string
	mu      sync.Mutex
	db      *bbolt.DB
	openErr error
	closed  bool
}

func NewStore(authDir string) *Store {
	return &Store{authDir: authDir}
}

// database must be called with the store locked.
func (s *Store) database() (*bbolt.DB, error) {
	if s.closed {
		return nil, errors.New("model usage store closed")
	}
	if s.db == nil && s.openErr == nil {
		s.db, s.openErr = openDatabase(s.authDir)
		if s.openErr != nil {
			log.WithError(s.openErr).Error("open model usage database")
		}
	}
	return s.db, s.openErr
}

func openDatabase(authDir string) (*bbolt.DB, error) {
	dir, errResolve := util.ResolveAuthDir(authDir)
	if errResolve != nil {
		return nil, errResolve
	}
	if errMkdir := os.MkdirAll(dir, 0o700); errMkdir != nil {
		return nil, errMkdir
	}
	return bbolt.Open(filepath.Join(dir, "model-usage.db"), 0o600, &bbolt.Options{Timeout: time.Second})
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.db != nil {
		errClose := s.db.Close()
		s.db = nil
		return errClose
	}
	return nil
}

// Rows returns a snapshot without consuming the usage queue.
func (s *Store) Rows(enabled bool) ([]Row, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []Row{}
	if !enabled && s.db == nil && !s.closed {
		dir, errResolve := util.ResolveAuthDir(s.authDir)
		if errResolve != nil {
			return nil, errResolve
		}
		if _, errStat := os.Stat(filepath.Join(dir, "model-usage.db")); errors.Is(errStat, os.ErrNotExist) {
			return rows, nil
		} else if errStat != nil {
			return nil, errStat
		}
	}
	db, errOpen := s.database()
	if errOpen != nil {
		return nil, errOpen
	}
	errView := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(rollupBucket)
		if bucket == nil {
			return nil
		}
		return bucket.ForEach(func(_, raw []byte) error {
			var row Row
			if errDecode := json.Unmarshal(raw, &row); errDecode != nil {
				return fmt.Errorf("decode model usage rollup: %w", errDecode)
			}
			rows = append(rows, row)
			return nil
		})
	})
	return rows, errView
}

func (s *Store) record(ctx context.Context, record usage.Record) error {
	if !usage.GenerateEnabled(record.Generate) {
		return nil
	}
	model := strings.TrimSpace(record.ResponseModel)
	if model == "" {
		model = strings.TrimSpace(record.Model)
	}
	if model == "" {
		return nil
	}
	provider := strings.TrimSpace(record.Provider)
	effort := strings.ToLower(strings.TrimSpace(record.ReasoningEffort))
	if effort == "" {
		effort = strings.ToLower(strings.TrimSpace(usage.ReasoningEffortFromContext(ctx)))
	}
	detail := usage.EnsureTokenBreakdownForProvider(record.Detail, record.Provider, record.ExecutorType)
	tokens := detail.TokenBreakdown
	if tokens.TotalTokens == 0 && (record.Failed || logging.GetResponseStatus(ctx) >= 400) {
		return nil
	}
	at := record.RequestedAt.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	key, errKey := json.Marshal([3]string{provider, model, effort})
	if errKey != nil {
		return errKey
	}
	cost, priced := estimateUSD(model, detail, at)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	db, errOpen := s.database()
	if errOpen != nil {
		return nil // The open error is logged and surfaced by Rows.
	}
	return db.Update(func(tx *bbolt.Tx) error {
		bucket, errBucket := tx.CreateBucketIfNotExists(rollupBucket)
		if errBucket != nil {
			return errBucket
		}
		row := Row{Provider: provider, Model: model, Effort: effort, FirstRecordedAt: at}
		if raw := bucket.Get(key); raw != nil {
			if errDecode := json.Unmarshal(raw, &row); errDecode != nil {
				return errDecode
			}
			if at.Before(row.FirstRecordedAt) {
				row.FirstRecordedAt = at
			}
		}
		row.Requests++
		row.InputTokens += tokens.Input.TotalTokens
		row.OutputTokens += tokens.Output.TotalTokens
		row.CachedInputTokens += tokens.Input.CacheReadTokens
		row.ReasoningTokens += tokens.Output.ReasoningTokens
		row.TotalTokens += tokens.TotalTokens
		switch {
		case priced:
			row.EstimatedUSD += cost
			row.PricedRequests++
		case tokens.TotalTokens > 0:
			row.UnpricedRequests++
		}
		data, errEncode := json.Marshal(row)
		if errEncode != nil {
			return errEncode
		}
		return bucket.Put(key, data)
	})
}

type storeKey struct{}

// WithStore attaches the rollup store for the server handling a request.
func WithStore(ctx context.Context, store *Store) context.Context {
	return context.WithValue(ctx, storeKey{}, store)
}

// InheritStore propagates the request's rollup store to a detached handler context.
func InheritStore(ctx, requestCtx context.Context) context.Context {
	if store, ok := requestCtx.Value(storeKey{}).(*Store); ok {
		return WithStore(ctx, store)
	}
	return ctx
}

type collector struct{}

func (collector) HandleUsage(ctx context.Context, record usage.Record) {
	if ctx == nil {
		return
	}
	if store, ok := ctx.Value(storeKey{}).(*Store); ok {
		if errRecord := store.record(ctx, record); errRecord != nil {
			log.WithError(errRecord).Warn("record model usage")
		}
	}
}

func init() {
	usage.RegisterPlugin(collector{})
}
