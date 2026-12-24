package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type config struct {
	root         string
	observed     map[string]int64  // Complete slot durations in milliseconds, when learning.
	DefaultGroup string            `yaml:"defaultGroup"`
	Concurrency  int               `yaml:"concurrency"`
	Timeout      time.Duration     `yaml:"timeout"`
	Fixtures     map[string]string `yaml:"fixtures"`
	Tests        []testConfig      `yaml:"tests"`
}

type testConfig struct {
	Name      string                  `yaml:"name"`
	Groups    []string                `yaml:"groups"`
	Labels    []string                `yaml:"labels"`
	Priority  int                     `yaml:"priority"`
	Exclusive bool                    `yaml:"exclusive"`
	Fixture   string                  `yaml:"fixture"`
	Image     string                  `yaml:"image"`
	Command   []string                `yaml:"command"`
	Report    string                  `yaml:"report"`
	Events    string                  `yaml:"events"`
	Evidence  bool                    `yaml:"evidence"`
	Pod       string                  `yaml:"pod"`
	Container string                  `yaml:"container"`
	Inventory string                  `yaml:"inventory"`
	Driver    []string                `yaml:"driver"`
	Renderer  []string                `yaml:"fixtureRenderer"`
	Debuggers map[string]debugProfile `yaml:"debug"`

	podTemplate  *core.PodTemplateSpec
	selection    *testSelection
	fixtureHash  string
	templateHash string
	replay       *replayPlan
	retry        bool
	caseJob      bool
	debug        *debugSession
	once         *onceWorkload
	progress     *workProgress
}

func loadConfig(root string) (config, error) {
	cfg := config{root: root, Concurrency: 1, Timeout: 3 * time.Minute}
	path := filepath.Join(root, ".peira", "config.yaml")
	file, err := os.Open(path)
	if err != nil {
		return cfg, err
	}
	defer file.Close()
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return cfg, fmt.Errorf("%s must contain one YAML document", path)
	}
	if cfg.Concurrency < 1 || cfg.Timeout <= 0 || len(cfg.Tests) == 0 {
		return cfg, fmt.Errorf("positive concurrency and timeout and at least one test are required")
	}
	for name, manifest := range cfg.Fixtures {
		if len(validation.IsDNS1123Label(name)) != 0 || manifest == "." || !filepath.IsLocal(manifest) {
			return cfg, fmt.Errorf("fixture %q requires a DNS label and a source-relative manifest path", name)
		}
		cfg.Fixtures[name] = filepath.Join(root, manifest)
	}
	seen := make(map[string]bool, len(cfg.Tests))
	defaultGroupExists := cfg.DefaultGroup == ""
	for _, test := range cfg.Tests {
		if strings.TrimSpace(test.Name) == "" || seen[test.Name] {
			return cfg, fmt.Errorf("test names must be nonempty and unique: %q", test.Name)
		}
		seen[test.Name] = true
		defaultGroupExists = defaultGroupExists || slices.Contains(test.Groups, cfg.DefaultGroup)
		if len(test.Driver) != 0 {
			if test.Driver[0] == "" || test.Image != "" || len(test.Command) != 0 || test.Pod != "" || test.Container != "" ||
				test.Inventory != "" || test.Events != "" || test.Evidence {
				return cfg, fmt.Errorf("test %q must configure only a case driver and case-level settings", test.Name)
			}
		} else if test.Pod == "" {
			if strings.TrimSpace(test.Image) == "" || len(test.Command) == 0 || test.Command[0] == "" || test.Container != "" {
				return cfg, fmt.Errorf("test %q requires an image and command, or a Pod file", test.Name)
			}
		} else if !filepath.IsLocal(test.Pod) || test.Pod == "." || test.Image != "" || len(test.Command) > 0 {
			return cfg, fmt.Errorf("test %q must specify a source-relative Pod file or inline image and command", test.Name)
		}
		if len(test.Renderer) != 0 && (len(test.Driver) == 0 || test.Renderer[0] == "" || test.Fixture != "") {
			return cfg, fmt.Errorf("test %q requires a case driver and a single fixture source to use fixtureRenderer", test.Name)
		}
		if test.Report != "junit" && test.Report != "ctrf" {
			return cfg, fmt.Errorf("test %q requires report format junit or ctrf", test.Name)
		}
		if test.Inventory != "" && (test.Inventory == "." || !filepath.IsLocal(test.Inventory)) {
			return cfg, fmt.Errorf("test %q requires a source-relative inventory path", test.Name)
		}
		if test.Events != "" && test.Events != "test2json" {
			return cfg, fmt.Errorf("test %q has unsupported event format %q", test.Name, test.Events)
		}
		if test.Fixture != "" && cfg.Fixtures[test.Fixture] == "" {
			return cfg, fmt.Errorf("test %q references undefined fixture %q", test.Name, test.Fixture)
		}
		for name, profile := range test.Debuggers {
			if strings.TrimSpace(name) == "" || (len(profile.Command) == 0 && len(profile.AttachCommand) == 0) ||
				(len(profile.Command) != 0 && profile.Command[0] == "") ||
				(len(profile.AttachCommand) != 0 && (profile.AttachCommand[0] == "" || !slices.ContainsFunc(profile.AttachCommand, func(arg string) bool {
					return strings.Contains(arg, "{pid}")
				}))) ||
				profile.Port < 1 || profile.Port > 65535 || strings.TrimSpace(profile.Protocol) == "" || strings.TrimSpace(profile.ReadyLog) == "" {
				return cfg, fmt.Errorf("test %q debug profile %q requires port, protocol, readyLog, and a command or attachCommand with {pid}", test.Name, name)
			}
		}
	}
	if !defaultGroupExists {
		return cfg, fmt.Errorf("default group %q has no tests", cfg.DefaultGroup)
	}
	return cfg, nil
}

func (test testConfig) fixtureName() string {
	if len(test.Renderer) != 0 {
		return "fixture"
	}
	return test.Fixture
}

func selectTests(cfg config, group, filter, label string) ([]testConfig, error) {
	if group == "" {
		group = cfg.DefaultGroup
	}
	var selected []testConfig
	for _, test := range cfg.Tests {
		if group != "" && !slices.Contains(test.Groups, group) {
			continue
		}
		if !strings.Contains(test.Name, filter) || label != "" && !slices.Contains(test.Labels, label) {
			continue
		}
		selected = append(selected, test)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no tests match group %q, name filter %q and label %q", group, filter, label)
	}
	sort.SliceStable(selected, func(i, j int) bool { return selected[i].Priority > selected[j].Priority })
	return selected, nil
}
