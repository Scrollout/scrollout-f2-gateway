// Command smtp-access answers Postfix and Rspamd from the settings copy of this mail server.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/messagesettings"
	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/policy"
	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/problem"
	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/reports"
	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/revisions"
	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/socketmap"
	"github.com/Scrollout/scrollout-f2-gateway/smtp-access/internal/tcp"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	code := start(ctx, os.LookupEnv, os.Stdout)
	stop()
	os.Exit(code)
}

// start gives the exit code. All that comes from outside is a parameter, so a test can start the service in its own process.
func start(ctx context.Context, lookup func(name string) (string, bool), output io.Writer) int {
	config := platform.NewConfig(lookup)
	logger := platform.NewLogger(output, "smtp-access", config.LogLevel())
	if err := run(ctx, config, logger); err != nil {
		logger.Error("the service ends with an error", slog.Any("error", err))
		return 1
	}
	return 0
}

// addresses are the ports of this service.
type addresses struct {
	policy, socketmap, messageSettings, health string
}

func run(ctx context.Context, config *platform.Config, logger *slog.Logger) error {
	source, folderName := config.Required("F2_SETTINGS_SOURCE"), config.Required("F2_SETTINGS_FOLDER")
	serverName, reportsAddress := config.Required("F2_SERVER_NAME"), config.Required("F2_REPORTS_ADDRESS")
	ports := addresses{
		policy: config.Port("F2_POLICY_PORT"), socketmap: config.Port("F2_SOCKETMAP_PORT"),
		messageSettings: config.Port("F2_MESSAGE_SETTINGS_PORT"), health: config.Port("F2_HEALTH_PORT"),
	}
	if err := config.Err(); err != nil {
		return err
	}
	client, err := revisions.NewClient(source)
	if err != nil {
		return fmt.Errorf("setting F2_SETTINGS_SOURCE: %w", err)
	}
	forReports, err := reports.NewClient(reportsAddress)
	if err != nil {
		return fmt.Errorf("setting F2_REPORTS_ADDRESS: %w", err)
	}
	reporter, err := reports.New(logger, serverName, forReports)
	if err != nil {
		return fmt.Errorf("setting F2_SERVER_NAME: %w", err)
	}
	folder, err := revisions.OpenFolder(folderName)
	if err != nil {
		return err
	}
	settings, err := revisions.Open(ctx, logger, folder, client, reporter)
	if err != nil {
		return errors.Join(err, folder.Close())
	}
	return errors.Join(serve(ctx, logger, ports, settings), folder.Close())
}

func serve(ctx context.Context, logger *slog.Logger, ports addresses, settings *revisions.Revisions) error {
	service, err := platform.NewService(logger, ports.health)
	if err != nil {
		return err
	}
	if err := errors.Join(
		addPostfix(ctx, logger, service, ports, settings),
		addMessageSettings(logger, service, ports, settings),
		service.Go(settings.Run),
	); err != nil {
		return err
	}
	return service.Run(ctx)
}

// addPostfix opens the two ports for Postfix.
func addPostfix(ctx context.Context, logger *slog.Logger, service *platform.Service, ports addresses, settings *revisions.Revisions) error {
	recipients, err := policy.New(logger, settings)
	if err != nil {
		return err
	}
	maps, err := socketmap.New(settings.Current)
	if err != nil {
		return err
	}
	forRecipients, err := tcp.Listen(ctx, logger, ports.policy, recipients.Answer)
	if err != nil {
		return err
	}
	forMaps, err := tcp.Listen(ctx, logger, ports.socketmap, maps.Answer)
	if err != nil {
		return err
	}
	return errors.Join(service.Go(forRecipients.Run), service.Go(forMaps.Run))
}

// addMessageSettings adds the HTTP server for Rspamd.
func addMessageSettings(logger *slog.Logger, service *platform.Service, ports addresses, settings *revisions.Revisions) error {
	fail, failErr := problem.Fault(logger)
	forRspamd, rspamdErr := messagesettings.Handler(logger, settings.Get)
	if err := errors.Join(failErr, rspamdErr); err != nil {
		return err
	}
	return service.Serve(platform.Port{Address: ports.messageSettings, Sender: platform.ConnectionAddress, Handler: forRspamd, Fail: fail})
}
