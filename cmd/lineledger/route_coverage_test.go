package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestEveryLaravelNamedRouteHasAManifestReplacement walks routes/*.php, resolves
// named-route groups (currently edit-locks. and api.v1.), and requires every
// first-party Laravel route to have a manifest row with a target, replacement
// or recorded retirement. A new Laravel route with no port fails here.
func TestEveryLaravelNamedRouteHasAManifestReplacement(t *testing.T) {
	root := filepath.Join("..", "..")
	manifestBytes, err := os.ReadFile(filepath.Join(root, "migration", "parity-manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Web struct {
			Entries []struct {
				Route       string `yaml:"route"`
				Disposition string `yaml:"disposition"`
				Target      string `yaml:"target"`
				Replacement string `yaml:"replacement"`
				Status      string `yaml:"status"`
			} `yaml:"entries"`
		} `yaml:"web"`
		Redirects struct {
			Entries []struct {
				From   string `yaml:"from"`
				Status string `yaml:"status"`
			} `yaml:"entries"`
		} `yaml:"redirects"`
	}
	if err := yaml.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	rows := map[string]bool{}
	for _, entry := range manifest.Web.Entries {
		rows[entry.Route] = true
		if entry.Disposition == "retire" {
			continue
		}
		if strings.TrimSpace(entry.Target) == "" && strings.TrimSpace(entry.Replacement) == "" {
			t.Errorf("web.%s has neither a target nor a replacement", entry.Route)
		}
	}
	text := ""
	for _, name := range []string{"web.php", "settings.php", "admin.php", "docs.php"} {
		data, err := os.ReadFile(filepath.Join(root, "old", "routes", name))
		if err != nil {
			t.Fatal(err)
		}
		text += string(data)
	}
	namePattern := regexp.MustCompile(`->name\(\s*'([^']+)'`)
	prefixes := map[string]bool{}
	var literals []string
	for _, match := range namePattern.FindAllStringSubmatch(text, -1) {
		name := match[1]
		if strings.HasSuffix(name, ".") {
			prefixes[name] = true
			continue
		}
		literals = append(literals, name)
	}
	var unresolved []string
	for _, name := range literals {
		if rows[name] {
			continue
		}
		matched := ""
		for prefix := range prefixes {
			if rows[prefix+name] {
				if matched != "" {
					t.Fatalf("route %q resolves to more than one manifest row", name)
				}
				matched = prefix + name
			}
		}
		if matched == "" {
			unresolved = append(unresolved, name)
		}
	}
	sort.Strings(unresolved)
	for _, name := range unresolved {
		t.Errorf("Laravel route %q has no web.* manifest row", name)
	}
	// Redirects are first-party routes too. Docs and settings redirects have
	// their own manifest rows; compare the manifest to the source instead of
	// silently carrying a stale row.
	redirectPattern := regexp.MustCompile(`Route::redirect\(\s*'([^']+)'`)
	sourceRedirects := map[string]bool{}
	for _, match := range redirectPattern.FindAllStringSubmatch(text, -1) {
		sourceRedirects["/"+strings.Trim(match[1], "/")] = true
	}
	manifestRedirects := map[string]bool{}
	retiredRedirects := map[string]bool{}
	for _, entry := range manifest.Redirects.Entries {
		if entry.Status == "retired" {
			retiredRedirects[entry.From] = true
			continue
		}
		manifestRedirects[entry.From] = true
	}
	for from := range sourceRedirects {
		if !manifestRedirects[from] {
			t.Errorf("Laravel redirect %q has no redirect.* manifest row", from)
		}
	}
	for from := range manifestRedirects {
		if !sourceRedirects[from] {
			t.Errorf("manifest redirect %q no longer exists in routes/*.php", from)
		}
	}
	for from := range retiredRedirects {
		if sourceRedirects[from] {
			t.Errorf("retired redirect %q still exists in routes/*.php", from)
		}
	}
}
