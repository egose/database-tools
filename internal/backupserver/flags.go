package backupserver

import "github.com/egose/database-tools/internal/toolconfig"

const (
	adminUsernameEnv = "BACKUPSERVER__ADMIN_USERNAME"
	adminPasswordEnv = "BACKUPSERVER__ADMIN_PASSWORD"
	defaultUsername  = "admin"
)

var (
	configFlag  = toolconfig.StringFlagDef{Name: "config", Usage: "path to the server YAML configuration", Defaults: []string{"backup-server.yaml"}}
	listenFlag  = toolconfig.StringFlagDef{Name: "listen", Usage: "override listenAddress from configuration"}
	versionFlag = toolconfig.BoolFlagDef{Name: "version", Usage: "show the version"}
)

func BindFlags(flags toolconfig.FlagBinder) (configPath, listenAddress *string, showVersion *bool) {
	return configFlag.Bind(flags, nil), listenFlag.Bind(flags, nil), versionFlag.Bind(flags, nil)
}

func FlagDocumentation() toolconfig.CommandDoc {
	return toolconfig.CommandDoc{
		Name:  "backup-server",
		Flags: []toolconfig.FlagDoc{configFlag.Doc(""), listenFlag.Doc(""), versionFlag.Doc("")},
		EnvVars: []toolconfig.EnvDoc{
			{EnvVar: adminUsernameEnv, DefaultValue: defaultUsername, Description: "HTTP Basic authentication username"},
			{EnvVar: adminPasswordEnv, Description: "Required HTTP Basic authentication password"},
		},
	}
}
