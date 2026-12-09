package app

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"sync"
)

const (
	maxFilenameBlacklistEntries = 500
	maxFilenameBlacklistLength  = 512
)

var filenameRegexCache sync.Map // string -> *regexp.Regexp

// normalizeFilenameBlacklist validates and normalizes download.filenameBlacklist
// into a deduplicated []any of trimmed pattern strings.
func normalizeFilenameBlacklist(raw any) ([]any, error) {
	if raw == nil {
		return []any{}, nil
	}
	var items []string
	switch v := raw.(type) {
	case []any:
		items = make([]string, 0, len(v))
		for _, entry := range v {
			s, ok := entry.(string)
			if !ok {
				return nil, errors.New("download.filenameBlacklist must be an array of pattern strings")
			}
			items = append(items, s)
		}
	case []string:
		items = v
	default:
		return nil, errors.New("download.filenameBlacklist must be an array of pattern strings")
	}
	out := make([]any, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		p := strings.TrimSpace(item)
		if p == "" {
			continue
		}
		if len(p) > maxFilenameBlacklistLength {
			return nil, fmt.Errorf("download.filenameBlacklist pattern exceeds %d characters", maxFilenameBlacklistLength)
		}
		if err := validateFilenameBlacklistPattern(p); err != nil {
			return nil, err
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		if len(out) >= maxFilenameBlacklistEntries {
			return nil, fmt.Errorf("download.filenameBlacklist exceeds %d patterns", maxFilenameBlacklistEntries)
		}
		out = append(out, p)
	}
	return out, nil
}

func validateFilenameBlacklistPattern(p string) error {
	if strings.HasPrefix(p, "re:") {
		expr := strings.TrimSpace(p[3:])
		if expr == "" {
			return errors.New("download.filenameBlacklist regex after 're:' cannot be empty")
		}
		if _, err := compileBlacklistRegex(expr); err != nil {
			return fmt.Errorf("invalid regex in download.filenameBlacklist (%q): %w", p, err)
		}
		return nil
	}
	if strings.ContainsAny(p, "*?[") {
		if _, err := path.Match(strings.ToLower(p), "sample"); err != nil {
			return fmt.Errorf("invalid glob pattern in download.filenameBlacklist (%q): %w", p, err)
		}
	}
	return nil
}

func compileBlacklistRegex(expr string) (*regexp.Regexp, error) {
	if cached, ok := filenameRegexCache.Load(expr); ok {
		return cached.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile("(?i)" + expr)
	if err != nil {
		return nil, err
	}
	filenameRegexCache.Store(expr, re)
	return re, nil
}

// filenameBlacklisted reports whether name matches any pattern in
// cfg["download"]["filenameBlacklist"].
//
// Matching is case-insensitive:
//   - "re:<expr>": regular expression against the filename
//   - patterns containing '*', '?' or '[': glob match against the full filename
//   - all other patterns: substring match anywhere in the filename
func filenameBlacklisted(cfg map[string]any, name string) bool {
	if cfg == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	dl, _ := cfg["download"].(map[string]any)
	if dl == nil {
		return false
	}
	raw := dl["filenameBlacklist"]
	if raw == nil {
		return false
	}
	lowerName := strings.ToLower(name)
	switch list := raw.(type) {
	case []any:
		for _, entry := range list {
			if p, ok := entry.(string); ok && matchFilenamePattern(p, name, lowerName) {
				return true
			}
		}
	case []string:
		for _, p := range list {
			if matchFilenamePattern(p, name, lowerName) {
				return true
			}
		}
	}
	return false
}

func matchFilenamePattern(pattern, name, lowerName string) bool {
	p := strings.TrimSpace(pattern)
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "re:") {
		expr := strings.TrimSpace(p[3:])
		if expr == "" {
			return false
		}
		re, err := compileBlacklistRegex(expr)
		return err == nil && re.MatchString(name)
	}
	if strings.ContainsAny(p, "*?[") {
		matched, err := path.Match(strings.ToLower(p), lowerName)
		return err == nil && matched
	}
	return strings.Contains(lowerName, strings.ToLower(p))
}
