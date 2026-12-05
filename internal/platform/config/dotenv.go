package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
)

// LoadDotEnv reads KEY=VALUE pairs from path into the process environment.
// A missing file is ignored. Variables already set in the environment are not
// overwritten.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("dotenv %s: %w", path, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for lineNum := 1; scanner.Scan(); lineNum++ {
		key, val, ok, err := parseDotEnvLine(scanner.Text())
		if err != nil {
			return fmt.Errorf("dotenv %s:%d: %w", path, lineNum, err)
		}
		if !ok {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, val); err != nil {
			return fmt.Errorf("dotenv %s:%d: %w", path, lineNum, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("dotenv %s: %w", path, err)
	}
	return nil
}

func parseDotEnvLine(raw string) (key, val string, ok bool, err error) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false, nil
	}
	if rest, hasExport := strings.CutPrefix(line, "export"); hasExport && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
		line = strings.TrimSpace(rest)
	}
	k, v, found := strings.Cut(line, "=")
	if !found {
		return "", "", false, errors.New("missing '='")
	}
	key = strings.TrimSpace(k)
	if key == "" {
		return "", "", false, errors.New("empty key")
	}
	val = parseDotEnvValue(strings.TrimSpace(v))
	return key, val, true, nil
}

func parseDotEnvValue(v string) string {
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return v[1 : len(v)-1]
	}
	if idx := strings.Index(v, " #"); idx >= 0 {
		v = strings.TrimSpace(v[:idx])
	}
	return v
}
