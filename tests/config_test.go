package tests

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Переменные, которые приложение читает из окружения.
var envReadByCode = regexp.MustCompile(`env(?:Int|Bool|Duration)?\("([A-Z][A-Z0-9_]+)"`)

// Переменные, которые compose-файл кладёт в контейнер.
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

// Переменная, которую приложение читает, но которой нет в compose, молча не
// доедет до контейнера: в `.env` она есть, в процессе — нет. Именно так
// интеграция с панелью однажды осталась выключенной без единой ошибки.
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

// .env.example — единственная документация по настройке. Переменная, которой
// там нет, для читателя не существует.
func TestEnvExampleDocumentsEveryConfigVar(t *testing.T) {
	source, err := os.ReadFile("../.env.example")
	if err != nil {
		t.Fatalf("read .env.example: %v", err)
	}
	text := string(source)

	// HTTP_ADDR задаётся самим compose и в .env не выносится.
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
