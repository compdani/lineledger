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

type jobsManifest struct {
	Jobs struct {
		Commands []struct {
			Signature string `yaml:"signature"`
			Source    string `yaml:"source"`
		} `yaml:"commands"`
		Schedules []struct {
			Signature string `yaml:"signature"`
			Cadence   string `yaml:"cadence"`
			Command   string `yaml:"command_key"`
		} `yaml:"schedules"`
		Queued []struct {
			Class    string `yaml:"class"`
			Source   string `yaml:"source"`
			Behavior string `yaml:"behavior"`
		} `yaml:"queued_jobs"`
	} `yaml:"jobs"`
}

func readJobsManifest(t *testing.T) jobsManifest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "migration", "parity-manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest jobsManifest
	if err := yaml.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestEveryLaravelCommandAndScheduleIsInTheManifest(t *testing.T) {
	manifest := readJobsManifest(t)
	commands := map[string]bool{}
	paths, err := filepath.Glob(filepath.Join("..", "..", "old", "app", "Console", "Commands", "*.php"))
	if err != nil {
		t.Fatal(err)
	}
	signaturePattern := regexp.MustCompile(`\$signature\s*=\s*'([^']+)'`)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		match := signaturePattern.FindStringSubmatch(string(data))
		if match == nil {
			continue
		}
		name := strings.Fields(match[1])[0]
		commands[name] = true
	}
	if len(commands) != 28 {
		t.Fatalf("Laravel declares %d commands, want 28", len(commands))
	}
	manifestCommands := map[string]string{}
	for _, row := range manifest.Jobs.Commands {
		manifestCommands[row.Signature] = row.Source
		if strings.TrimSpace(row.Source) == "" {
			t.Errorf("command %s has no Laravel source", row.Signature)
		}
	}
	for name := range commands {
		if _, ok := manifestCommands[name]; !ok {
			t.Errorf("Laravel command %q has no jobs.command.* row", name)
		}
	}
	for name := range manifestCommands {
		if !commands[name] {
			t.Errorf("manifest command %q no longer exists", name)
		}
	}

	scheduleData, err := os.ReadFile(filepath.Join("..", "..", "old", "routes", "console.php"))
	if err != nil {
		t.Fatal(err)
	}
	schedulePattern := regexp.MustCompile(`Schedule::command\(\s*'([^']+)'`)
	schedules := map[string]bool{}
	for _, match := range schedulePattern.FindAllStringSubmatch(string(scheduleData), -1) {
		schedules[match[1]] = true
	}
	if len(schedules) != 13 {
		t.Fatalf("Laravel schedules %d commands, want 13", len(schedules))
	}
	manifestSchedules := map[string]bool{}
	for _, row := range manifest.Jobs.Schedules {
		manifestSchedules[row.Signature] = true
		if strings.TrimSpace(row.Cadence) == "" {
			t.Errorf("schedule %s has no cadence", row.Signature)
		}
	}
	for name := range schedules {
		if !manifestSchedules[name] {
			t.Errorf("Laravel schedule %q has no jobs.schedule.* row", name)
		}
	}
	for name := range manifestSchedules {
		if !schedules[name] {
			t.Errorf("manifest schedule %q no longer exists", name)
		}
	}
}

func TestEveryLaravelQueuedJobIsInTheManifest(t *testing.T) {
	manifest := readJobsManifest(t)
	var source []string
	paths, err := filepath.Glob(filepath.Join("..", "..", "old", "app", "Jobs", "**", "*.php"))
	if err != nil {
		t.Fatal(err)
	}
	more, err := filepath.Glob(filepath.Join("..", "..", "old", "app", "Jobs", "*.php"))
	if err != nil {
		t.Fatal(err)
	}
	paths = append(paths, more...)
	classPattern := regexp.MustCompile(`class\s+([A-Za-z0-9_]+)[^{]*implements[^{]*ShouldQueue`)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if match := classPattern.FindStringSubmatch(string(data)); match != nil {
			source = append(source, match[1])
		}
	}
	sort.Strings(source)
	if len(source) != 10 {
		t.Fatalf("Laravel declares %d queued job classes, want 10: %v", len(source), source)
	}
	manifestClasses := map[string]bool{}
	for _, row := range manifest.Jobs.Queued {
		manifestClasses[row.Class] = true
		if strings.TrimSpace(row.Behavior) == "" {
			t.Errorf("queued job %s has no behavior", row.Class)
		}
	}
	for _, class := range source {
		if !manifestClasses[class] {
			t.Errorf("queued job %q has no jobs.queued.* row", class)
		}
	}
	for class := range manifestClasses {
		found := false
		for _, candidate := range source {
			if candidate == class {
				found = true
			}
		}
		if !found {
			t.Errorf("manifest queued job %q no longer exists", class)
		}
	}
}
