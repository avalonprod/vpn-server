package organization

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"unicode"

	"github.com/spaceszone/vpn-server/internal/storage"
)

const (
	maxSlugLength    = 40
	slugSuffixLength = 3
)

// Зарезервированные имена: попадают в имя сквада в панели и в служебные пути,
// поэтому организация не должна их занимать.
var reservedSlugs = map[string]bool{
	"admin": true, "api": true, "app": true, "auth": true, "docs": true,
	"health": true, "join": true, "root": true, "s": true, "static": true,
	"support": true, "system": true, "www": true,
}

// Кириллица встречается в названиях компаний постоянно, а slug должен быть
// латиницей: он идёт в имя сквада и в имена пользователей панели.
var translit = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e",
	'ж': "zh", 'з': "z", 'и': "i", 'й': "y", 'к': "k", 'л': "l", 'м': "m",
	'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u",
	'ф': "f", 'х': "h", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "sch",
	'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
}

// Slugify превращает название компании в код: латиница, цифры и дефис.
func Slugify(name string) string {
	var b strings.Builder

	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case translit[r] != "":
			b.WriteString(translit[r])
		case unicode.IsSpace(r), r == '-', r == '_', r == '.':
			b.WriteByte('-')
		}
	}

	slug := strings.Trim(collapseDashes(b.String()), "-")
	if len(slug) > maxSlugLength {
		slug = strings.Trim(slug[:maxSlugLength], "-")
	}
	return slug
}

func collapseDashes(value string) string {
	var b strings.Builder

	prevDash := false
	for _, r := range value {
		if r == '-' {
			if !prevDash {
				b.WriteRune(r)
			}
			prevDash = true
			continue
		}
		prevDash = false
		b.WriteRune(r)
	}
	return b.String()
}

// UniqueSlug подбирает свободный код: к занятому или зарезервированному
// добавляется случайный суффикс. Уникальность всё равно закрыта индексом —
// это лишь способ не отдавать пользователю ошибку из-за совпадения названий.
func (s *Store) UniqueSlug(ctx context.Context, name string) (string, error) {
	base := Slugify(name)
	if base == "" {
		base = "org"
	}

	for attempt := range 5 {
		candidate := base
		if attempt > 0 || reservedSlugs[candidate] {
			suffix, err := randomSuffix()
			if err != nil {
				return "", err
			}
			candidate = base + "-" + suffix
		}

		_, err := s.GetBySlug(ctx, candidate)
		if errors.Is(err, storage.ErrNotFound) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("organization: cannot allocate slug")
}

func randomSuffix() (string, error) {
	buf := make([]byte, slugSuffixLength)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
