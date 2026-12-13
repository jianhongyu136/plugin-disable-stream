package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/regexp"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"gopkg.in/yaml.v3"
)

type rule struct {
	provider string
	protocol translator.Format
	patterns []*regexp.Regexp
}

type config struct {
	rules []rule
}

func parseConfig(raw []byte) (*config, error) {
	var request struct {
		Schema uint32 `json:"schema_version"`
		Config []byte `json:"config_yaml"`
	}
	if json.Unmarshal(raw, &request) != nil || request.Schema < pluginabi.SchemaVersion {
		return nil, fmt.Errorf("expected plugin schema version %d or newer", pluginabi.SchemaVersion)
	}
	var settings struct {
		Enabled bool `yaml:"enabled"`
		Rules   []struct {
			Provider string   `yaml:"provider"`
			Models   []string `yaml:"models"`
			Aliases  []string `yaml:"model_aliases"`
		} `yaml:"rules"`
	}
	if err := yaml.Unmarshal(request.Config, &settings); err != nil {
		return nil, errors.New("invalid disable-stream YAML configuration")
	}
	cfg := &config{}
	if !settings.Enabled {
		return cfg, nil
	}
	for index, item := range settings.Rules {
		current := rule{provider: strings.ToLower(strings.TrimSpace(item.Provider))}
		switch current.provider {
		case "gemini", "vertex":
			current.protocol = translator.FormatGemini
		case "claude":
			current.protocol = translator.FormatClaude
		default:
			group, ok := strings.CutPrefix(current.provider, "openai-compatible-")
			if !ok || group == "" || strings.ContainsAny(group, "*?") {
				return nil, fmt.Errorf("rules[%d].provider must be gemini, vertex, claude or openai-compatible-<name>", index)
			}
			current.protocol = translator.FormatOpenAI
		}
		for _, model := range append(item.Models, item.Aliases...) {
			model = strings.TrimSpace(model)
			if model == "" {
				return nil, fmt.Errorf("rules[%d] contains an empty model pattern", index)
			}
			expr := strings.NewReplacer(`\*`, `.*`, `\?`, `.`).Replace(regexp.QuoteMeta(model))
			pattern, err := regexp.Compile("^" + expr + "$")
			if err != nil {
				return nil, fmt.Errorf("rules[%d] contains an invalid model pattern", index)
			}
			current.patterns = append(current.patterns, pattern)
		}
		if len(current.patterns) == 0 {
			return nil, fmt.Errorf("rules[%d] requires models or model_aliases", index)
		}
		cfg.rules = append(cfg.rules, current)
	}
	return cfg, nil
}

func (cfg *config) match(model string) *rule {
	model = strings.TrimSpace(model)
	if cfg == nil || model == "" {
		return nil
	}
	for index := range cfg.rules {
		for _, pattern := range cfg.rules[index].patterns {
			if pattern.MatchString(model) {
				return &cfg.rules[index]
			}
		}
	}
	return nil
}
