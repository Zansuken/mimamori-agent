package setup

import (
	"context"
	"strings"
	"testing"

	"github.com/Zansuken/mimamori-agent/internal/screen"
)

func TestTheEnvironmentOfAnAddress(t *testing.T) {
	for api, want := range map[string]string{
		"https://mimamori.dev":                         "",
		"https://mimamori-staging.den-hub.workers.dev": "Mimamori Staging",
		"https://staging.mimamori.dev":                 "Mimamori Staging",
		"http://localhost:5173":                        "Mimamori Local",
		"http://127.0.0.1:8787":                        "Mimamori Local",
		"http://[::1]:5173":                            "Mimamori Local",
		"http://192.168.1.20:5173":                     "Mimamori Local",
		"http://172.32.0.1":                            "",
		"https://localhost.example.com":                "",
		"::nonsense":                                   "",
	} {
		if got := environment(api); got != want {
			t.Errorf("environment(%q) = %q, want %q", api, got, want)
		}
	}
}

func TestTheQuestionNamesItsEnvironment(t *testing.T) {
	names := func(texts []screen.Text) bool {
		for _, text := range texts {
			if strings.Contains(text.Text, "Mimamori") && text.Row == 2 {
				return true
			}
		}
		return false
	}
	if !names(questionTexts("Acme", "maya on mbp", "Mimamori Staging", 0)(46)) {
		t.Error("staging is not named")
	}
	if names(questionTexts("Acme", "maya on mbp", "", 0)(46)) {
		t.Error("production is named")
	}

	for site, want := range map[string]string{
		"Mimamori Staging": "Acme?\nmaya on mbp\nMimamori Staging\n\n  1.",
		"":                 "Acme?\nmaya on mbp\n\n  1.",
	} {
		term := newTerm(nil)
		ctx, stop := context.WithCancel(context.Background())
		stop()
		askPlain(ctx, term, testTiming, "Acme", "maya on mbp", site)
		if !strings.Contains(term.shown(), want) {
			t.Errorf("with %q the plain question is %q", site, term.shown())
		}
	}
}
