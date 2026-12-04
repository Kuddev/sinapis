package store

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Kuddev/sinapis/internal/filelock"
)

func TestCacheRemovalRespectsActiveLock(t *testing.T) {
	data := []byte("verified content")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer srv.Close()
	c := cache(t)
	a := artifact(data, srv.URL)
	result, err := c.Fetch(context.Background(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := c.List()
	if err != nil || len(entries) != 1 || entries[0].Partial {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	lock, err := filelock.Acquire(result.Path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Remove(a.SHA256); !errors.Is(err, filelock.ErrBusy) {
		t.Fatal("cache removal ignored active lock", err)
	}
	lock.Close()
	if err := c.Remove(a.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(result.Path); !os.IsNotExist(err) {
		t.Fatal("cache entry retained")
	}
	if err := c.Remove("../../escape"); err == nil {
		t.Fatal("invalid hash accepted")
	}
}
