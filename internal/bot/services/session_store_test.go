package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type fakeRedisCommander struct {
	data      map[string]map[string]string
	expires   map[string]time.Duration
	hgetError error
	closed    bool
}

func newFakeRedisCommander() *fakeRedisCommander {
	return &fakeRedisCommander{
		data:    make(map[string]map[string]string),
		expires: make(map[string]time.Duration),
	}
}

func (f *fakeRedisCommander) HSet(_ context.Context, key string, values ...interface{}) *redis.IntCmd {
	cmd := redis.NewIntCmd(context.Background())
	if len(values) != 2 {
		cmd.SetErr(errors.New("unexpected hset payload"))
		return cmd
	}
	field, _ := values[0].(string)
	payload, _ := values[1].([]byte)
	if _, ok := f.data[key]; !ok {
		f.data[key] = make(map[string]string)
	}
	f.data[key][field] = string(payload)
	cmd.SetVal(1)
	return cmd
}

func (f *fakeRedisCommander) HGet(_ context.Context, key, field string) *redis.StringCmd {
	cmd := redis.NewStringCmd(context.Background())
	if f.hgetError != nil {
		cmd.SetErr(f.hgetError)
		return cmd
	}
	fields := f.data[key]
	payload, ok := fields[field]
	if !ok {
		cmd.SetErr(redis.Nil)
		return cmd
	}
	cmd.SetVal(payload)
	return cmd
}

func (f *fakeRedisCommander) Expire(_ context.Context, key string, expiration time.Duration) *redis.BoolCmd {
	cmd := redis.NewBoolCmd(context.Background())
	f.expires[key] = expiration
	cmd.SetVal(true)
	return cmd
}

func (f *fakeRedisCommander) Incr(_ context.Context, key string) *redis.IntCmd {
	cmd := redis.NewIntCmd(context.Background())
	cmd.SetVal(1)
	return cmd
}

func (f *fakeRedisCommander) Ping(_ context.Context) *redis.StatusCmd {
	cmd := redis.NewStatusCmd(context.Background())
	cmd.SetVal("PONG")
	return cmd
}

func (f *fakeRedisCommander) Close() error {
	f.closed = true
	return nil
}

func TestRedisBotSessionStoreSaveAndGetDownloadChoice(t *testing.T) {
	client := newFakeRedisCommander()
	store := &RedisBotSessionStore{client: client}
	ttl := 30 * time.Minute

	err := store.SaveDownloadChoice(context.Background(), 42, "tok_1", DownloadChoice{
		URL:       "https://example.com/video",
		Quality:   "720p",
		DirectURL: "https://cdn.example.com/video.mp4",
		Platform:  "youtube",
		Title:     "Sample",
	}, ttl)
	if err != nil {
		t.Fatalf("SaveDownloadChoice error = %v", err)
	}

	choice, err := store.GetDownloadChoice(context.Background(), 42, "tok_1")
	if err != nil {
		t.Fatalf("GetDownloadChoice error = %v", err)
	}
	if choice.URL != "https://example.com/video" {
		t.Fatalf("choice.URL = %q, want %q", choice.URL, "https://example.com/video")
	}
	if choice.Quality != "720p" {
		t.Fatalf("choice.Quality = %q, want %q", choice.Quality, "720p")
	}
	if choice.DirectURL != "https://cdn.example.com/video.mp4" {
		t.Fatalf("choice.DirectURL = %q", choice.DirectURL)
	}
	if choice.Platform != "youtube" {
		t.Fatalf("choice.Platform = %q", choice.Platform)
	}
	if got := client.expires[downloadChoiceKey(42)]; got != ttl {
		t.Fatalf("ttl = %v, want %v", got, ttl)
	}
}

func TestRedisBotSessionStoreMissingDownloadChoice(t *testing.T) {
	store := &RedisBotSessionStore{client: newFakeRedisCommander()}

	choice, err := store.GetDownloadChoice(context.Background(), 42, "missing")
	if err == nil {
		t.Fatalf("expected error, got choice = %#v", choice)
	}
	if choice != nil {
		t.Fatalf("choice = %#v, want nil", choice)
	}
}
