package store

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type CustomTheme struct {
	ID    string            `json:"id"`
	Name  string            `json:"name"`
	Light map[string]string `json:"light"`
	Dark  map[string]string `json:"dark"`
}

type CustomThemes []CustomTheme

var (
	customThemeID = regexp.MustCompile(`^custom-[a-z0-9-]{1,64}$`)
	themeColor    = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// Preferences are decoded over previous values. Replace the entire list rather
// than letting a partial palette inherit keys from an unrelated theme by index.
func (themes *CustomThemes) UnmarshalJSON(data []byte) error {
	var next []CustomTheme
	if err := json.Unmarshal(data, &next); err != nil {
		return err
	}
	if len(next) > 32 {
		return errors.New("too many custom themes")
	}
	seen := make(map[string]bool)
	keys := []string{"background", "sidebar", "surface", "foreground", "secondary", "accent", "selection", "border"}
	for _, t := range next {
		if seen[t.ID] || !customThemeID.MatchString(t.ID) || strings.TrimSpace(t.Name) == "" || utf8.RuneCountInString(t.Name) > 64 || strings.IndexFunc(t.Name, unicode.IsControl) >= 0 {
			return errors.New("invalid custom theme ID or name")
		}
		seen[t.ID] = true
		for _, colors := range []map[string]string{t.Light, t.Dark} {
			if len(colors) != len(keys) {
				return errors.New("invalid theme palette")
			}
			for _, k := range keys {
				if !themeColor.MatchString(colors[k]) {
					return errors.New("invalid theme color: " + k)
				}
			}
		}
	}
	*themes = next
	return nil
}
