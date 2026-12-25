package ews

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/export"
	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
	"github.com/ehlo-pl/gomailtesttool/internal/common/quiet"
)

// EWS response types for GetItem (MIME content).

type getItemResponseEnvelope struct {
	XMLName struct{}        `xml:"Envelope"`
	Body    getItemRespBody `xml:"Body"`
}

type getItemRespBody struct {
	Response getItemResponse `xml:"GetItemResponse"`
}

type getItemResponse struct {
	ResponseMessages getItemRespMessages `xml:"ResponseMessages"`
}

type getItemRespMessages struct {
	Message getItemRespMessage `xml:"GetItemResponseMessage"`
}

type getItemRespMessage struct {
	ResponseClass string       `xml:"ResponseClass,attr"`
	ResponseCode  string       `xml:"ResponseCode"`
	MessageText   string       `xml:"MessageText"`
	Items         getItemItems `xml:"Items"`
}

type getItemItems struct {
	Message getItemMessage `xml:"Message"`
}

type getItemMessage struct {
	ItemId      ewsItemId `xml:"ItemId"`
	Subject     string    `xml:"Subject"`
	MimeContent string    `xml:"MimeContent"`
}

type deleteItemResponseEnvelope struct {
	Body struct {
		Response struct {
			Messages struct {
				Message struct {
					ResponseClass string `xml:"ResponseClass,attr"`
					ResponseCode  string `xml:"ResponseCode"`
					MessageText   string `xml:"MessageText"`
				} `xml:"DeleteItemResponseMessage"`
			} `xml:"ResponseMessages"`
		} `xml:"DeleteItemResponse"`
	} `xml:"Body"`
}

// exportMessages searches by subject and/or Message-ID, downloads MIME content,
// and writes each matching message as a .eml file.
func exportMessages(ctx context.Context, config *Config, csvLogger logger.Logger, slogLogger *slog.Logger) error {
	fmt.Printf("Searching and exporting messages from https://%s:%d%s...\n\n", config.Host, config.Port, config.EWSPath)

	if shouldWrite, _ := csvLogger.ShouldWriteHeader(); shouldWrite {
		_ = csvLogger.WriteHeader([]string{
			"Action", "Status", "Server", "Port", "Username",
			"MessageId", "Subject", "FilePath", "Error",
		})
	}

	writeRow := func(msgId, subject, filePath, errStr string) {
		status := "SUCCESS"
		if errStr != "" {
			status = "FAILURE"
		}
		if logErr := csvLogger.WriteRow([]string{
			config.Action, status, config.Host,
			fmt.Sprintf("%d", config.Port), config.Username,
			msgId, subject, filePath, errStr,
		}); logErr != nil {
			logger.LogError(slogLogger, "Failed to write CSV row", "error", logErr)
		}
	}

	ewsClient, err := NewEWSClient(config)
	if err != nil {
		writeRow("", "", "", err.Error())
		return err
	}

	// Build FindItem SOAP body based on which search criteria are provided.
	var findBody string
	msgID := strings.TrimSpace(config.MessageID)
	subj := strings.TrimSpace(config.Subject)

	switch {
	case msgID != "" && subj != "":
		findBody = fmt.Sprintf(findItemByBothSOAPBodyFmt, config.Count, xmlEscape(msgID), xmlEscape(subj))
	case msgID != "":
		findBody = fmt.Sprintf(findItemByMsgIDSOAPBodyFmt, config.Count, xmlEscape(msgID))
	default:
		findBody = fmt.Sprintf(findItemBySubjectSOAPBodyFmt, config.Count, xmlEscape(subj))
	}

	findRespBytes, err := ewsClient.SendSOAP(ctx, findBody)
	if err != nil {
		fmt.Printf("✗ FindItem failed: %s\n", err)
		writeRow("", "", "", err.Error())
		logger.LogError(slogLogger, "FindItem failed", "error", err)
		return err
	}

	var findEnvelope findItemResponseEnvelope
	if xmlErr := xml.Unmarshal(findRespBytes, &findEnvelope); xmlErr != nil {
		writeRow("", "", "", xmlErr.Error())
		return xmlErr
	}

	findMsg := findEnvelope.Body.Response.ResponseMessages.Message
	if findMsg.ResponseClass != "Success" {
		errMsg := fmt.Sprintf("EWS FindItem error: %s — %s", findMsg.ResponseCode, findMsg.MessageText)
		writeRow("", "", "", errMsg)
		return errors.New(errMsg)
	}

	items := findMsg.RootFolder.Items
	if len(items) == 0 {
		fmt.Println("No matching messages found.")
		writeRow("", "", "", "no matches found")
		return nil
	}

	var exportDir string
	if config.Action != ActionDeleteMessages {
		exportDir, err = export.CreateExportDir(config.ExportDir)
		if err != nil {
			return err
		}
		fmt.Printf("Export directory: %s\n\n", exportDir)
	}

	successCount := 0
	var failures []error
	fail := func(subject, path string, err error) {
		fmt.Printf("✗ %s: %v\n", subject, err)
		writeRow("", subject, path, err.Error())
		failures = append(failures, err)
	}
	for _, item := range items {
		if config.Action == ActionDeleteMessages {
			if err := deleteEWSMessage(ctx, ewsClient, item.ItemId.ID); err != nil {
				fail(item.Subject, "", err)
				continue
			}
			fmt.Printf("  Deleted: %s\n", item.Subject)
			writeRow("", item.Subject, "", "")
			successCount++
			continue
		}

		// Fetch raw MIME via GetItem.
		getMIMEBody := fmt.Sprintf(getItemMIMESOAPBodyFmt, xmlEscape(item.ItemId.ID))
		start := time.Now()
		getRespBytes, getErr := ewsClient.SendSOAP(ctx, getMIMEBody)
		elapsed := time.Since(start).Milliseconds()
		_ = elapsed

		if getErr != nil {
			logger.LogError(slogLogger, "GetItem failed", "item_id", item.ItemId.ID, "error", getErr)
			fail(item.Subject, "", getErr)
			continue
		}

		var getEnvelope getItemResponseEnvelope
		if xmlErr := xml.Unmarshal(getRespBytes, &getEnvelope); xmlErr != nil {
			fail(item.Subject, "", xmlErr)
			continue
		}

		getMsg := getEnvelope.Body.Response.ResponseMessages.Message
		if getMsg.ResponseClass != "Success" {
			fail(item.Subject, "", fmt.Errorf("EWS GetItem error: %s — %s", getMsg.ResponseCode, getMsg.MessageText))
			continue
		}

		mimeData, decErr := base64.StdEncoding.DecodeString(getMsg.Items.Message.MimeContent)
		if decErr != nil {
			fail(item.Subject, "", fmt.Errorf("base64 decode error: %w", decErr))
			continue
		}

		subject := getMsg.Items.Message.Subject
		if subject == "" {
			subject = item.Subject
		}
		safeSubject := export.SanitizeFilename(strings.TrimSpace(subject))
		if len(safeSubject) > 80 {
			safeSubject = safeSubject[:80]
		}
		emlPath, writeErr := export.WriteUnique(filepath.Join(exportDir, safeSubject+"_"+sanitizeID(item.ItemId.ID)+".eml"), mimeData)
		if writeErr != nil {
			fail(subject, "", writeErr)
			continue
		}

		if config.Delete {
			if err := deleteEWSMessage(ctx, ewsClient, item.ItemId.ID); err != nil {
				fail(subject, emlPath, fmt.Errorf("exported, but not deleted: %w", err))
				continue
			}
			fmt.Printf("  Deleted: %s\n", subject)
		}

		fmt.Printf("  Exported: %s\n", emlPath)
		quiet.Row(emlPath)
		writeRow("", subject, emlPath, "")
		successCount++
	}

	action := "exported"
	if config.Action == ActionDeleteMessages {
		action = "deleted"
	}
	fmt.Printf("\n✓ %s %d/%d messages\n", strings.ToUpper(action[:1])+action[1:], successCount, len(items))
	logger.LogInfo(slogLogger, config.Action+" completed", "total", len(items), "success", successCount)
	return export.Incomplete(action, len(items), failures)
}

func deleteEWSMessage(ctx context.Context, client *EWSClient, itemID string) error {
	body := fmt.Sprintf(`<m:DeleteItem DeleteType="MoveToDeletedItems" SendMeetingCancellations="SendToNone"><m:ItemIds><t:ItemId Id="%s"/></m:ItemIds></m:DeleteItem>`, xmlEscape(itemID))
	response, err := client.SendSOAP(ctx, body)
	if err != nil {
		return fmt.Errorf("DeleteItem request failed: %w", err)
	}
	var envelope deleteItemResponseEnvelope
	if err := xml.Unmarshal(response, &envelope); err != nil {
		return fmt.Errorf("failed to parse DeleteItem response: %w", err)
	}
	result := envelope.Body.Response.Messages.Message
	if result.ResponseClass != "Success" {
		return fmt.Errorf("EWS DeleteItem error: %s — %s", result.ResponseCode, result.MessageText)
	}
	return nil
}

// sanitizeID returns the last 16 characters of an EWS item ID for use in filenames.
func sanitizeID(id string) string {
	if len(id) > 16 {
		id = id[len(id)-16:]
	}
	return export.SanitizeFilename(id)
}
