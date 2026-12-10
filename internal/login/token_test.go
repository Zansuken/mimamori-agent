package login

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

const goodToken = "mima_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_AbCdE"

func TestATokenLinksACloudEnvironmentWithoutPrintingIt(t *testing.T) {
	home := t.TempDir()
	var out bytes.Buffer
	if err := FromToken(home, "https://mimamori.dev/", goodToken, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), goodToken) {
		t.Error("the token was printed")
	}
	creds, err := credentials.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != goodToken || creds.API != "https://mimamori.dev" || creds.Name != CloudName {
		t.Errorf("saved %+v", creds)
	}
}

func TestAWrongTokenLinksNothing(t *testing.T) {
	for _, token := range []string{"", "abc", "mimv_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_AbCdE"} {
		home := t.TempDir()
		var out bytes.Buffer
		if err := FromToken(home, "https://mimamori.dev", token, &out); err == nil {
			t.Errorf("token %q was accepted", token)
		}
		if _, err := credentials.Load(home); err == nil {
			t.Errorf("token %q left credentials", token)
		}
	}
}
