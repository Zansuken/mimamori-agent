package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// imageClient downloads a prompt's images. It follows no redirect: the runner token goes to the Mimamori API only.
var imageClient = &http.Client{
	Timeout:       time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// fileClient downloads a prompt's files: longer for them, on a slow line, and no redirect either.
var fileClient = &http.Client{
	Timeout:       5 * time.Minute,
	CheckRedirect: imageClient.CheckRedirect,
}

// downloadImage gets an image of a thread of this machine from Mimamori (decision 0073), in memory: it is never
// written on the machine by mima. The ids were checked when their command was read.
func downloadImage(ctx context.Context, home, thread, image string) ([]byte, error) {
	body, err := download(ctx, imageClient, home, thread, "images", image)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, drive.MaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) > drive.MaxImageBytes {
		return nil, fmt.Errorf("%d bytes", len(raw))
	}
	return raw, nil
}

// downloadFile opens a file of a thread of this machine (decision 0119). The manager checks its size as it saves it.
func downloadFile(ctx context.Context, home, thread, file string) (io.ReadCloser, error) {
	return download(ctx, fileClient, home, thread, "files", file)
}

// download asks Mimamori for one attachment of a thread of this machine, with the runner token.
func download(ctx context.Context, client *http.Client, home, thread, kind, id string) (io.ReadCloser, error) {
	creds, err := credentials.Load(home)
	if err != nil {
		return nil, err
	}
	if creds.RunnerToken == "" {
		return nil, errors.New("no runner token")
	}
	url := strings.TrimRight(creds.API, "/") + "/api/runner/threads/" + thread + "/" + kind + "/" + id
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+creds.RunnerToken)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	return resp.Body, nil
}
