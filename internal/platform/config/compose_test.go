package config

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func readRepoFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", name))
	require.NoError(t, err)
	return string(b)
}

func TestCompose_KeysAreConfigKeys(t *testing.T) {
	known := map[string]bool{EnvPrefix + "_VERSION": true, EnvPrefix + "_PORT": true}
	for _, k := range WalkEnvKeys(EnvPrefix) {
		known[k.Key] = true
	}
	keyRef := regexp.MustCompile(EnvPrefix + `_[A-Z0-9_]+`)
	for _, name := range []string{"compose.yaml", "compose.env.example"} {
		for _, key := range keyRef.FindAllString(readRepoFile(t, name), -1) {
			if !known[key] {
				t.Errorf("%s names %s, which is not a config key", name, key)
			}
		}
	}
}

func TestCompose_DefaultsPassValidation(t *testing.T) {
	var doc struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(readRepoFile(t, "compose.yaml")), &doc))
	app, ok := doc.Services[strings.ToLower(EnvPrefix)]
	require.True(t, ok, "compose.yaml has no app service")

	quickStart := map[string]string{
		EnvPrefix + "_GENESIS_EMAIL":           "admin@example.com",
		EnvPrefix + "_GENESIS_PASSWORD":        "change-me",
		EnvPrefix + "_HTTP_STATE_SECRET":       strings.Repeat("ab", 32),
		EnvPrefix + "_SECURITY_ENCRYPTION_KEY": strings.Repeat("cd", 32),
	}
	ref := regexp.MustCompile(`\$\{(\w+)(?::([-?])([^}]*))?\}`)
	envFile := map[string]string{}
	for line := range strings.Lines(readRepoFile(t, "compose.env.example")) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(k, "#") {
			envFile[k] = v
		}
	}
	maps.Copy(envFile, quickStart)
	t.Setenv("HOME", t.TempDir())
	for k, v := range envFile {
		t.Setenv(k, v)
	}
	for key, raw := range app.Environment {
		value := ref.ReplaceAllStringFunc(raw, func(m string) string {
			sub := ref.FindStringSubmatch(m)
			if v, ok := envFile[sub[1]]; ok && v != "" {
				return v
			}
			if sub[2] == "?" {
				t.Fatalf("compose.yaml requires %s, which the quick start does not set", sub[1])
			}
			return sub[3]
		})
		t.Setenv(key, value)
	}

	_, err := Load("", withCwdOverride(t, t.TempDir()))
	require.NoError(t, err)
}
