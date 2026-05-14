package config

import (
	"bufio"
	"os"
	"strings"
)

// LoadEnvFile parses a dotenv-style file: blank lines and `#` comments are
// skipped, an `export ` prefix is allowed, and surrounding single/double
// quotes around the value are stripped.
func LoadEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(line[len("export "):])
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[0] == v[len(v)-1] {
			v = v[1 : len(v)-1]
		}
		out[k] = v
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ApplyToProcess pushes the map into the current process environment.
// When overrideExisting is false, vars that already exist are preserved
// (useful so real OS env wins over .env defaults).
func ApplyToProcess(m map[string]string, overrideExisting bool) {
	for k, v := range m {
		if !overrideExisting {
			if _, ok := os.LookupEnv(k); ok {
				continue
			}
		}
		_ = os.Setenv(k, v)
	}
}
