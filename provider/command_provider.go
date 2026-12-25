package provider

import (
	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/command"
	"github.com/osbits/gorgany/v2/command/db"
	"github.com/osbits/gorgany/v2/command/domain"
	"github.com/osbits/gorgany/v2/command/session"
	"github.com/osbits/gorgany/v2/err"
)

type CommandProvider struct {
	commands []core.ICommand
}

func NewCommandProvider() *CommandProvider {
	return &CommandProvider{
		commands: []core.ICommand{
			&command.VersionCommand{},
			&db.DiffCommand{},
			&db.MigrateCommand{},
			&db.SeedCommand{},
			&domain.RegisterDomainsCommand{},
			// H4. The sixth built-in. Nothing in the framework swept the sessions table:
			// ClearExpiredSessionsJob claimed to be "registered by the standard setup" and
			// was registered by nothing, while DbProvider adds the sessions migration
			// unconditionally — so every database-backed app had a table that only grew.
			&session.GcCommand{},
		},
	}
}

func (thiz *CommandProvider) AddCommand(cmd core.ICommand) {
	thiz.commands = append(thiz.commands, cmd)
}

func (thiz *CommandProvider) Register(container core.IContainer) {
	err.HandleErrorWithStacktrace(container.SingletonLazy(func() core.IConsoleContext {
		return &command.ConsoleContext{}
	}))
}

func (thiz *CommandProvider) Boot(container core.IContainer) {
	err.HandleErrorWithStacktrace(container.Invoke(func(consoleContext core.IConsoleContext) {
		for _, c := range thiz.commands {
			if e := container.Make(c); e != nil {
				err.HandleError(e)
				return
			}
			consoleContext.RegisterCommand(c)
		}
	}))
}
