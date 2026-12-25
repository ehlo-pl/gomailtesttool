package ews

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
)

// autodiscover sends a SOAP GetUserSettings request to the Autodiscover
// endpoint. In a hybrid deployment, a mailbox moved to Exchange Online is
// answered with RedirectAddress (its targetAddress); the redirect is then
// followed with the anonymous Autodiscover v2 endpoint of Exchange Online.
func autodiscover(ctx context.Context, config *Config, csvLogger logger.Logger, slogLogger *slog.Logger) error {
	fmt.Printf("Testing EWS Autodiscover for %s\n", config.Username)

	if shouldWrite, _ := csvLogger.ShouldWriteHeader(); shouldWrite {
		if err := csvLogger.WriteHeader([]string{
			"Action", "Status", "Server", "Port", "Email",
			"InternalEwsUrl", "ExternalEwsUrl", "UserDisplayName", "ADServer",
			"Response_Time_ms", "Error",
		}); err != nil {
			logger.LogError(slogLogger, "Failed to write CSV header", "error", err)
		}
	}

	ewsClient, err := NewEWSClient(config)
	if err != nil {
		writeAutodiscoverCSV(csvLogger, slogLogger, config, nil, 0, err.Error())
		return err
	}
	fmt.Printf("  Endpoint: %s\n\n", ewsClient.AutodiscoverUrl())
	logger.LogDebug(slogLogger, "Sending Autodiscover GetUserSettings", "email", config.Username)

	res, err := Autodiscover(ctx, config, config.Username)
	var elapsed int64
	if res != nil {
		elapsed = res.Elapsed.Milliseconds()
	}
	if err != nil {
		fmt.Printf("✗ Autodiscover failed: %s\n", err)
		writeAutodiscoverCSV(csvLogger, slogLogger, config, nil, elapsed, err.Error())
		logger.LogError(slogLogger, "autodiscover failed", "error", err)
		return err
	}

	if res.Redirected() {
		fmt.Printf("→ Autodiscover redirect: %s %s\n", res.ErrorCode, res.RedirectTarget)
		quiet.Row(res.ErrorCode, res.RedirectTarget)
		logger.LogInfo(slogLogger, "autodiscover redirect", "code", res.ErrorCode, "target", res.RedirectTarget)
		if res.ErrorCode == AutodiscoverRedirectAddress && res.RedirectTarget != "" {
			v2, v2err := AutodiscoverV2(ctx, config, DefaultCloudAutodiscoverHost, res.RedirectTarget)
			if v2err != nil {
				errMsg := "redirect not resolved by Exchange Online: " + v2err.Error()
				fmt.Printf("✗ %s\n", errMsg)
				writeAutodiscoverCSV(csvLogger, slogLogger, config, nil, elapsed, errMsg)
				return errors.New(errMsg)
			}
			fmt.Printf("✓ Exchange Online Autodiscover (%s): EWS URL %s\n", DefaultCloudAutodiscoverHost, v2.URL)
			quiet.Row(v2.URL)
			writeAutodiscoverCSV(csvLogger, slogLogger, config, map[string]string{"ExternalEwsUrl": v2.URL}, elapsed, "")
			return nil
		}
		writeAutodiscoverCSV(csvLogger, slogLogger, config, nil, elapsed, "")
		return nil
	}

	if !res.OK() {
		errMsg := fmt.Sprintf("Autodiscover error: %s — %s", res.ErrorCode, res.ErrorMessage)
		fmt.Printf("✗ %s\n", errMsg)
		writeAutodiscoverCSV(csvLogger, slogLogger, config, nil, elapsed, errMsg)
		return errors.New(errMsg)
	}

	settings := res.Settings
	fmt.Println("✓ Autodiscover succeeded")
	fmt.Printf("\nUser Settings for %s:\n", res.Email)
	if v := settings["UserDisplayName"]; v != "" {
		fmt.Printf("  Display Name:       %s\n", v)
	}
	if v := settings["InternalEwsUrl"]; v != "" {
		fmt.Printf("  Internal EWS URL:   %s\n", v)
		quiet.Row(v)
	}
	if v := settings["ExternalEwsUrl"]; v != "" {
		fmt.Printf("  External EWS URL:   %s\n", v)
		if v != settings["InternalEwsUrl"] {
			quiet.Row(v)
		}
	}
	if v := settings["ActiveDirectoryServer"]; v != "" {
		fmt.Printf("  AD Server:          %s\n", v)
	}
	fmt.Printf("\n  Response time: %d ms\n\n", elapsed)
	fmt.Println("✓ Autodiscover test completed")

	logger.LogInfo(slogLogger, "autodiscover completed",
		"mailbox", res.Email,
		"internal_ews", settings["InternalEwsUrl"],
		"elapsed_ms", elapsed)

	writeAutodiscoverCSV(csvLogger, slogLogger, config, settings, elapsed, "")
	return nil
}

func writeAutodiscoverCSV(
	csvLogger logger.Logger, slogLogger *slog.Logger,
	config *Config, settings map[string]string, elapsed int64, errStr string,
) {
	status := "SUCCESS"
	if errStr != "" {
		status = "FAILURE"
	}
	internalEWS, externalEWS, displayName, adServer := "", "", "", ""
	if settings != nil {
		internalEWS = settings["InternalEwsUrl"]
		externalEWS = settings["ExternalEwsUrl"]
		displayName = settings["UserDisplayName"]
		adServer = settings["ActiveDirectoryServer"]
	}
	if logErr := csvLogger.WriteRow([]string{
		config.Action, status, config.Host,
		fmt.Sprintf("%d", config.Port), config.Username,
		internalEWS, externalEWS, displayName, adServer,
		fmt.Sprintf("%d", elapsed), errStr,
	}); logErr != nil {
		logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
	}
}
