package serve

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"

	"github.com/ehlo-pl/gomailtesttool/internal/common/bootstrap"
	"github.com/ehlo-pl/gomailtesttool/internal/queue"
	"github.com/ehlo-pl/gomailtesttool/internal/webui"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// checkUI refuses to run actions for other computers: the API key would let
// them use this one to reach any mail server.
func checkUI(cfg *Config) error {
	if !cfg.UIActions {
		return nil
	}
	if !cfg.EnableUI {
		return fmt.Errorf("--ui-actions needs the web interface; remove --ui=false")
	}
	if ip := net.ParseIP(cfg.Listen); cfg.Listen != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("--ui-actions needs a loopback address such as --listen 127.0.0.1, not %q", cfg.Listen)
	}
	return nil
}

// newUI creates the web interface with the settings of the server.
func newUI(ctx context.Context, root *cobra.Command, v *viper.Viper, cfg *Config, mode queue.Mode, slogger *slog.Logger) (*webui.UI, error) {
	// Messages sent by an action use the queue of the server, or none.
	overrides := map[string]string{"queue": string(mode)}
	if db := v.GetString("queue-db"); db != "" {
		overrides["queue-db"] = db
	}
	configPath := v.GetString("config")
	return webui.New(webui.Options{
		Actions:   cfg.UIActions,
		Root:      root,
		Overrides: overrides,
		Defaults: func(protocol string) (map[string]string, error) {
			return sectionSettings(configPath, protocol)
		},
		Context: ctx,
		Logger:  slogger,
	})
}

// sectionSettings returns the settings of a protocol in the configuration file.
func sectionSettings(configPath, protocol string) (map[string]string, error) {
	section := viper.New()
	if err := bootstrap.LoadConfigFileSection(section, configPath, protocol); err != nil {
		return nil, err
	}
	settings := map[string]string{}
	for _, key := range section.AllKeys() {
		if list, ok := section.Get(key).([]any); ok {
			parts := make([]string, len(list))
			for i, part := range list {
				parts[i] = fmt.Sprint(part)
			}
			settings[key] = strings.Join(parts, ",")
			continue
		}
		settings[key] = section.GetString(key)
	}
	return settings, nil
}
