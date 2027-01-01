package i18n

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"golang.org/x/text/language"

	"flitkin/internal/privatefile"
)

type Locale string

const (
	English Locale = "en"
	Chinese Locale = "zh-CN"
)

func ParseLocale(tag string) (Locale, bool) {
	tag, _, _ = strings.Cut(tag, ".")
	tag, _, _ = strings.Cut(tag, "@")
	tag = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"))
	switch tag {
	case "zh", "zh-cn", "zh-sg", "zh-hans":
		return Chinese, true
	case "en":
		return English, true
	}
	if strings.HasPrefix(tag, "zh-hans-") {
		return Chinese, true
	}
	if strings.HasPrefix(tag, "en-") {
		return English, true
	}
	return "", false
}

func Match(tag string) Locale {
	if locale, ok := ParseLocale(tag); ok {
		return locale
	}
	return English
}

func MatchList(list string) (Locale, bool) {
	seen := false
	for item := range strings.SplitSeq(list, ":") {
		tag, _, _ := strings.Cut(item, ".")
		tag, _, _ = strings.Cut(tag, "@")
		tag = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"))
		if tag == "" {
			continue
		}
		seen = true
		if tag == "c" || tag == "posix" {
			return English, true
		}
		if locale, ok := ParseLocale(tag); ok {
			return locale, true
		}
	}
	if !seen {
		return "", false
	}
	return English, true
}

func FromEnv() (Locale, bool) {
	for _, key := range []string{"FLITKIN_LANG", "LC_ALL", "LANGUAGE", "LC_MESSAGES", "LANG"} {
		v := os.Getenv(key)
		if key == "FLITKIN_LANG" || key == "LANGUAGE" {
			if locale, ok := MatchList(v); ok {
				return locale, true
			}
			continue
		}
		if strings.TrimSpace(v) != "" {
			return Match(v), true
		}
	}
	return "", false
}

func ForBrowser(header string) Locale {
	if header == "" || len(header) > 2048 {
		return English
	}
	tags, _, _ := language.ParseAcceptLanguage(header)
	for _, tag := range tags {
		if Match(tag.String()) == Chinese {
			return Chinese
		}
		if base, _ := tag.Base(); base.String() == "en" {
			return English
		}
	}
	return English
}

var chinese atomic.Bool

func SetLanguage(locale Locale) { chinese.Store(locale == Chinese) }
func Language() Locale {
	if chinese.Load() {
		return Chinese
	}
	return English
}

type catalog map[string]string

func (l Locale) Text(key string, args ...any) string {
	messages := en
	if l == Chinese {
		messages = zhCN
	}
	if len(args) > 0 {
		switch args[0] {
		case 1, int64(1), uint64(1):
			if one, ok := messages[key+".one"]; ok {
				return fmt.Sprintf(one, args...)
			}
		}
	}
	format, ok := messages[key]
	if !ok {
		format, ok = en[key]
		if !ok {
			return key
		}
	}
	if len(args) == 0 {
		return format
	}
	return fmt.Sprintf(format, args...)
}

func Text(key string, args ...any) string { return Language().Text(key, args...) }

const filename = "display-language"

func loadSaved(dir string) (Locale, bool) {
	if dir == "" {
		return "", false
	}
	path := filepath.Join(dir, filename)
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() <= 32 {
		if f, err := privatefile.OpenMetadata(path); err == nil {
			data, err := io.ReadAll(io.LimitReader(f, 33))
			f.Close()
			if tag := Locale(strings.TrimSpace(string(data))); err == nil && len(data) <= 32 && (tag == Chinese || tag == English) {
				return tag, true
			}
		}
	}
	return "", false
}

func Load(dir string) Locale {
	if tag, ok := loadSaved(dir); ok {
		return tag
	}
	if tag, ok := FromEnv(); ok {
		return tag
	}
	return English
}

func LoadCLI(dir string) Locale {
	if tag, ok := FromEnv(); ok {
		return tag
	}
	return Load(dir)
}

func (l Locale) Save(dir string) error {
	if dir == "" || l != English && l != Chinese {
		return os.ErrInvalid
	}
	f, err := privatefile.CreateTemp(dir, ".display-language-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(string(l) + "\n")
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, filename))
}
