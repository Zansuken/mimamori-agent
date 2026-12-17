package serve

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/drive"
)

const imageID = "3f1c9a52-6d1e-4b7a-8c20-5e9d4a7b1c36"

func TestDownloadImage(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the token went elsewhere: %q", r.Header.Get("Authorization"))
	}))
	defer elsewhere.Close()
	answer := func(w http.ResponseWriter) { _, _ = w.Write([]byte("image bytes")) }
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/runner/threads/"+threadID+"/images/"+imageID || r.Header.Get("Authorization") != "Bearer mimr_one" {
			t.Errorf("asked %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		answer(w)
	}))
	defer api.Close()
	home := t.TempDir()
	if err := credentials.Save(home, credentials.Credentials{API: api.URL + "/", Token: "mima_x", RunnerToken: "mimr_one"}); err != nil {
		t.Fatal(err)
	}
	got, err := downloadImage(context.Background(), home, threadID, imageID)
	if err != nil || string(got) != "image bytes" {
		t.Fatalf("got %q %v", got, err)
	}

	for name, bad := range map[string]func(w http.ResponseWriter){
		"a redirect": func(w http.ResponseWriter) {
			w.Header().Set("Location", elsewhere.URL)
			w.WriteHeader(http.StatusFound)
		},
		"a refusal": func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) },
		"nothing":   func(http.ResponseWriter) {},
		"too much":  func(w http.ResponseWriter) { _, _ = w.Write(make([]byte, drive.MaxImageBytes+1)) },
	} {
		answer = bad
		if got, err := downloadImage(context.Background(), home, threadID, imageID); err == nil {
			t.Errorf("%s: got %d bytes", name, len(got))
		} else if strings.Contains(err.Error(), "mimr_") {
			t.Errorf("%s: the error names the token", name)
		}
	}
}
