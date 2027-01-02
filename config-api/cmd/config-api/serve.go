package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/api"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/apply"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/database"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/login"
	"github.com/Scrollout/scrollout-f2-gateway/config-api/internal/settings"
	"github.com/Scrollout/scrollout-f2-shared/platform"
)

func serveWorker(ctx context.Context, config *platform.Config, logger *slog.Logger) error {
	healthAddress := config.Port("F2_HEALTH_PORT")
	if err := config.Err(); err != nil {
		return err
	}
	opened, err := database.Open(ctx, "")
	if err != nil {
		return err
	}
	defer opened.Close()
	publications, err := apply.NewStore(opened)
	if err != nil {
		return err
	}
	worker, err := apply.NewWorker(logger, publications)
	if err != nil {
		return err
	}
	service, err := platform.NewService(logger, healthAddress)
	if err != nil {
		return err
	}
	if err := service.Go(worker.Run); err != nil {
		return err
	}
	return service.Run(ctx)
}

// apiSettings are the settings of the process types read and write.
type apiSettings struct {
	healthAddress, settingsAddress string
	certificateFile, keyFile       string
	rules                          login.TokenRules
	// Only for read.
	publishedAddress string
	// Only for write.
	reportsAddress string
	gateway        settings.Gateway
}

func readAPISettings(process processType, config *platform.Config) (apiSettings, error) {
	found := apiSettings{
		healthAddress:   config.Port("F2_HEALTH_PORT"),
		settingsAddress: config.Port("F2_SETTINGS_PORT"),
		certificateFile: config.Required("F2_CERTIFICATE_FILE"),
		keyFile:         config.Required("F2_KEY_FILE"),
		rules: login.TokenRules{
			Issuer:    config.Required("F2_ISSUER"),
			Audience:  config.Required("F2_AUDIENCE"),
			RoleClaim: config.Required("F2_ROLE_CLAIM"),
			Role:      config.Required("F2_ADMINISTRATOR_ROLE"),
		},
	}
	if process == readProcess {
		found.publishedAddress = config.Port("F2_PUBLISHED_PORT")
		return found, config.Err()
	}
	found.reportsAddress = config.Port("F2_REPORTS_PORT")
	gateway, err := readGateway(config)
	found.gateway = gateway
	return found, errors.Join(config.Err(), err)
}

// serveAPI runs one of the process types read and write.
func serveAPI(ctx context.Context, process processType, config *platform.Config, logger *slog.Logger) error {
	found, err := readAPISettings(process, config)
	if err != nil {
		return err
	}
	opened, err := database.Open(ctx, "")
	if err != nil {
		return err
	}
	defer opened.Close()
	tokens, err := login.NewTokens(found.rules)
	if err != nil {
		return err
	}
	handlers, err := api.New(logger, opened, tokens, found.gateway)
	if err != nil {
		return err
	}
	service, err := platform.NewService(logger, found.healthAddress)
	if err != nil {
		return err
	}
	// loadTime is the limit for the tries to load the keys of the identity provider at the start. An access token of Keycloak ends
	// after this time. So each open session then needs the provider itself, and a request loads the keys.
	const loadTime = 5 * time.Minute
	err = service.Go(func(ctx context.Context) error { return tokens.Load(ctx, logger, loadTime) })
	if err != nil {
		return err
	}
	certificate, err := platform.LoadCertificate(logger, found.certificateFile, found.keyFile)
	if err != nil {
		return err
	}
	if err := addHandlers(service, certificate, process, handlers, found); err != nil {
		return err
	}
	return service.Run(ctx)
}

// The admin proxy is outside the mesh, so its port has an own certificate.
func addHandlers(service *platform.Service, certificate *platform.Certificate, process processType, handlers *api.API, found apiSettings) error {
	port := platform.Port{
		Address: found.settingsAddress, Certificate: certificate, Sender: platform.ForwardedAddress, Handler: handlers.Read(), Fail: handlers.Fault,
	}
	if process == writeProcess {
		write, err := handlers.Write()
		if err != nil {
			return err
		}
		port.Handler = write
		return errors.Join(
			service.Serve(port),
			service.Serve(platform.Port{
				Address: found.reportsAddress, Sender: platform.ConnectionAddress, Handler: handlers.Reports(), Fail: handlers.Fault,
			}))
	}
	return errors.Join(
		service.Serve(port),
		service.Serve(platform.Port{
			Address: found.publishedAddress, Sender: platform.ConnectionAddress, Handler: handlers.Published(), Fail: handlers.Fault,
		}))
}

// readGateway reads the names, addresses and networks that no next hop may have. Each one is a list with commas.
func readGateway(config *platform.Config) (settings.Gateway, error) {
	// An empty entry is a host that this site does not have, e.g. the login host if it uses its own identity provider.
	names := slices.DeleteFunc(strings.Split(config.Required("F2_GATEWAY_NAMES"), ","), func(name string) bool { return name == "" })
	var faults error
	var addresses []netip.Addr
	for text := range strings.SplitSeq(config.Required("F2_GATEWAY_ADDRESSES"), ",") {
		address, err := netip.ParseAddr(text)
		if err != nil {
			faults = errors.Join(faults, fmt.Errorf("setting F2_GATEWAY_ADDRESSES: %w", err))
		}
		addresses = append(addresses, address)
	}
	var networks []netip.Prefix
	for text := range strings.SplitSeq(config.Required("F2_CLUSTER_NETWORKS"), ",") {
		network, err := netip.ParsePrefix(text)
		if err != nil {
			faults = errors.Join(faults, fmt.Errorf("setting F2_CLUSTER_NETWORKS: %w", err))
		}
		networks = append(networks, network)
	}
	if faults != nil {
		return settings.Gateway{}, faults
	}
	return settings.NewGateway(names, addresses, networks)
}
