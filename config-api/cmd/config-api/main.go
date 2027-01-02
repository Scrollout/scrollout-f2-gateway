// Command config-api is the settings API. It has one process type for each task:
//
//	config-api read     answers all reads, and gives the published revisions to the mail servers
//	config-api write    checks and stores changes
//	config-api worker   publishes revisions and stores the result of each change
//	config-api migrate  changes the tables to the newest version, then ends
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

	"github.com/Scrollout/scrollout-f2-gateway/config-api/db"
	"github.com/Scrollout/scrollout-f2-shared/platform"
	"github.com/Scrollout/scrollout-f2-shared/postgres"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	code := program{os.LookupEnv, os.Stdout, os.Stderr}.start(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

// program has all that comes from outside. So a test can start the service in its own process.
type program struct {
	lookup              func(name string) (string, bool)
	output, errorOutput io.Writer
}

// start gives the exit code.
func (p program) start(ctx context.Context, arguments []string) int {
	process, err := processOf(arguments)
	if err != nil {
		// A person reads this. Without a process type, the log has no name for the service.
		_, _ = fmt.Fprintln(p.errorOutput, "config-api:", err)
		return 1
	}
	config := platform.NewConfig(p.lookup)
	logger := platform.NewLogger(p.output, "config-"+string(process), config.LogLevel())
	if err := run(ctx, process, config, logger); err != nil {
		logger.Error("the service ends with an error", slog.Any("error", err))
		return 1
	}
	return 0
}

// processType says which part of the settings service runs in this process.
type processType string

const (
	readProcess    processType = "read"
	writeProcess   processType = "write"
	workerProcess  processType = "worker"
	migrateProcess processType = "migrate"
)

func processOf(arguments []string) (processType, error) {
	if len(arguments) != 1 {
		return "", errors.New("usage: config-api read | write | worker | migrate")
	}
	switch process := processType(arguments[0]); process {
	case readProcess, writeProcess, workerProcess, migrateProcess:
		return process, nil
	default:
		return "", fmt.Errorf("unknown process type %q: use read, write, worker or migrate", process)
	}
}

func run(ctx context.Context, process processType, config *platform.Config, logger *slog.Logger) error {
	switch process {
	case migrateProcess:
		if err := config.Err(); err != nil {
			return err
		}
		return postgres.Migrate(ctx, logger, "", db.Files())
	case workerProcess:
		return serveWorker(ctx, config, logger)
	case readProcess, writeProcess:
		return serveAPI(ctx, process, config, logger)
	default:
		return fmt.Errorf("the process type %q has no program", process)
	}
}
