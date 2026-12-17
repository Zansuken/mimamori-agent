package drive

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

var (
	png  = Image{ID: "3f1c9a52-6d1e-4b7a-8c20-5e9d4a7b1c36", Type: "image/png"}
	jpeg = Image{ID: "c81d4e2e-bcf2-4e1a-9d3b-2b7f0a6c5d18", Type: "image/jpeg"}
)

// withImages opens the setup's manager again with fetch as its download.
func withImages(t *testing.T, fetch func(ctx context.Context, thread, image string) ([]byte, error)) *setup {
	t.Helper()
	s := newSetup(t)
	s.m.Close()
	s.fetch = fetch
	s.open()
	return s
}

// What the fake claude read on stdin, as the one stream-json user message it must be.
type userMessage struct {
	Type    string `json:"type"`
	Message struct {
		Role    string `json:"role"`
		Content []struct {
			Type   string `json:"type"`
			Text   string `json:"text"`
			Source *struct {
				Type      string `json:"type"`
				MediaType string `json:"media_type"`
				Data      []byte `json:"data"`
			} `json:"source"`
		} `json:"content"`
	} `json:"message"`
}

func TestATurnWithImagesUsesStreamJSON(t *testing.T) {
	var asked []string
	s := withImages(t, func(_ context.Context, thread, image string) ([]byte, error) {
		asked = append(asked, thread+"/"+image)
		return []byte("bytes of " + image), nil
	})
	s.m.Start(id, "~/code/api", false, "reply to this", "default", "plan", png, jpeg)
	entries := s.waitTurns(id, 1)
	if entries[0].Kind != KindPrompt || len(entries[0].Images) != 2 || entries[0].Images[0] != png {
		t.Errorf("the prompt names its images: %+v", entries[0])
	}
	if last := entries[len(entries)-1]; last.Status != StatusDone {
		t.Errorf("turn %+v", last)
	}
	if strings.Join(asked, " ") != id+"/"+png.ID+" "+id+"/"+jpeg.ID {
		t.Errorf("asked %q", asked)
	}
	call := s.calls()[0]
	if !strings.Contains(strings.Join(call.Args, " "), "--input-format stream-json") {
		t.Errorf("args %q", call.Args)
	}
	if strings.Count(call.Prompt, "\n") != 1 {
		t.Errorf("one line on stdin, got %d", strings.Count(call.Prompt, "\n"))
	}
	var sent userMessage
	if err := json.Unmarshal([]byte(call.Prompt), &sent); err != nil {
		t.Fatal(err)
	}
	content := sent.Message.Content
	if sent.Type != "user" || sent.Message.Role != "user" || len(content) != 3 {
		t.Fatalf("sent %+v", sent)
	}
	for i, want := range []Image{png, jpeg} {
		source := content[i].Source
		if content[i].Type != "image" || source == nil || source.Type != "base64" || source.MediaType != want.Type || string(source.Data) != "bytes of "+want.ID {
			t.Errorf("image %d: %+v", i, content[i])
		}
	}
	if content[2].Type != "text" || content[2].Text != "reply to this" {
		t.Errorf("text %+v", content[2])
	}
}

func TestAnImageWithoutText(t *testing.T) {
	s := withImages(t, func(context.Context, string, string) ([]byte, error) { return []byte("x"), nil })
	s.m.Start(id, "~/code/api", false, "", "default", "plan", png)
	entries := s.waitTurns(id, 1)
	if entries[0].Kind != KindPrompt || entries[0].Text != "" || len(entries[0].Images) != 1 {
		t.Errorf("prompt %+v", entries[0])
	}
	var sent userMessage
	if err := json.Unmarshal([]byte(s.calls()[0].Prompt), &sent); err != nil || len(sent.Message.Content) != 1 {
		t.Errorf("no empty text block: %+v %v", sent, err)
	}
}

func TestATurnWithoutImagesIsUnchanged(t *testing.T) {
	s := withImages(t, func(context.Context, string, string) ([]byte, error) {
		t.Error("nothing to download")
		return nil, errors.New("no")
	})
	s.m.Start(id, "~/code/api", false, "reply to this", "default", "plan")
	s.waitTurns(id, 1)
	call := s.calls()[0]
	if call.Prompt != "reply to this" || strings.Contains(strings.Join(call.Args, " "), "--input-format") {
		t.Errorf("call %+v", call)
	}
}

func TestAFailedDownloadFailsTheTurn(t *testing.T) {
	s := withImages(t, func(context.Context, string, string) ([]byte, error) {
		return nil, errors.New("GET https://example.test/secret: 500")
	})
	s.m.Start(id, "~/code/api", false, "reply", "default", "plan", png)
	entries := s.waitTurns(id, 1)
	last := entries[len(entries)-1]
	if last.Status != StatusFailed || last.Error == nil || *last.Error != noImage {
		t.Errorf("turn %+v", last)
	}
	if len(s.calls()) != 0 {
		t.Error("claude must not run without the image")
	}
}

func TestStopDuringADownload(t *testing.T) {
	started := make(chan struct{})
	s := withImages(t, func(ctx context.Context, _, _ string) ([]byte, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	s.m.Start(id, "~/code/api", false, "reply", "default", "plan", png)
	<-started
	s.m.Stop(id)
	entries := s.waitTurns(id, 1)
	if last := entries[len(entries)-1]; last.Status != StatusStopped {
		t.Errorf("turn %+v", last)
	}
	if len(s.calls()) != 0 {
		t.Error("claude must not run after Stop")
	}
}
