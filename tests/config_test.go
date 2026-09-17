package tests

import (
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/spaceszone/vpn-server/internal/config"
)

var envReadByCode = regexp.MustCompile(`env(?:List|Int|Bool|Duration|Emails|Prefixes)?\("([A-Z][A-Z0-9_]+)"`)

var envInCompose = regexp.MustCompile(`(?m)^      ([A-Z][A-Z0-9_]+):`)

func configVars(t *testing.T) []string {
	t.Helper()

	source, err := os.ReadFile("../internal/config/config.go")
	if err != nil {
		t.Fatalf("read config: %v", err)
	}

	seen := map[string]bool{}
	for _, match := range envReadByCode.FindAllStringSubmatch(string(source), -1) {
		seen[match[1]] = true
	}
	if len(seen) == 0 {
		t.Fatal("не нашли ни одной переменной в config.go — сломался разбор")
	}

	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func composeVars(t *testing.T, path string) map[string]bool {
	t.Helper()

	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	seen := map[string]bool{}
	for _, match := range envInCompose.FindAllStringSubmatch(string(source), -1) {
		seen[match[1]] = true
	}
	return seen
}

func TestComposePassesEveryConfigVar(t *testing.T) {
	for _, compose := range []string{"../docker-compose.yml", "../docker-compose.prod.yml"} {
		passed := composeVars(t, compose)

		var missing []string
		for _, name := range configVars(t) {
			if !passed[name] {
				missing = append(missing, name)
			}
		}

		if len(missing) > 0 {
			t.Errorf("%s не пробрасывает переменные, которые читает приложение:\n  %s",
				compose, strings.Join(missing, "\n  "))
		}
	}
}

func TestEnvExampleDocumentsEveryConfigVar(t *testing.T) {
	source, err := os.ReadFile("../.env.example")
	if err != nil {
		t.Fatalf("read .env.example: %v", err)
	}
	text := string(source)

	skip := map[string]bool{"HTTP_ADDR": true}

	var missing []string
	for _, name := range configVars(t) {
		if skip[name] {
			continue
		}
		if !strings.Contains(text, name) {
			missing = append(missing, name)
		}
	}

	if len(missing) > 0 {
		t.Errorf(".env.example не описывает переменные:\n  %s", strings.Join(missing, "\n  "))
	}
}

func TestBrokenNotificationAddressStopsTheStart(t *testing.T) {
	t.Setenv("PLAN_REQUEST_EMAILS", "sales@acme.com, не адрес")

	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "PLAN_REQUEST_EMAILS") {
		t.Fatalf("опечатка в адресе обязана ронять старт, получили: %v", err)
	}
}

func TestNotificationAddressesAreListedOnce(t *testing.T) {
	t.Setenv("JWT_SECRET", "secret-long-enough-for-tests")
	t.Setenv("PLAN_REQUEST_EMAILS", " sales@acme.com ,SALES@acme.com, boss@acme.com ")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("конфиг: %v", err)
	}

	want := []string{"sales@acme.com", "boss@acme.com"}
	if !slices.Equal(cfg.PlanRequestTo, want) {
		t.Fatalf("адреса разобраны как %v, ждали %v", cfg.PlanRequestTo, want)
	}
}
