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

// downloadImage gets an image of a thread of this machine from Mimamori (decision 0073), in memory: it is never
// written on the machine by mima. The ids were checked when their command was read.
func downloadImage(ctx context.Context, home, thread, image string) ([]byte, error) {
	creds, err := credentials.Load(home)
	if err != nil {
		return nil, err
	}
	if creds.RunnerToken == "" {
		return nil, errors.New("no runner token")
	}
	url := strings.TrimRight(creds.API, "/") + "/api/runner/threads/" + thread + "/images/" + image
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+creds.RunnerToken)
	resp, err := imageClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, drive.MaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) > drive.MaxImageBytes {
		return nil, fmt.Errorf("%d bytes", len(raw))
	}
	return raw, nil
}
