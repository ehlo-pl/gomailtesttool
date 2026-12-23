package ews

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/fetch"
)

const (
	// fetchPageSize is the MaxEntriesReturned of one FindItem page.
	fetchPageSize = 100
	// fetchMaxBody caps a GetItem response with MIME content (base64 of the
	// message plus the SOAP envelope).
	fetchMaxBody = 64 << 20
)

// findItemPagedSOAPBodyFmt lists items of one folder, oldest first.
// Args: page size, page offset, optional restriction XML, folder id XML.
const findItemPagedSOAPBodyFmt = `    <m:FindItem Traversal="Shallow">
      <m:ItemShape>
        <t:BaseShape>IdOnly</t:BaseShape>
        <t:AdditionalProperties>
          <t:FieldURI FieldURI="item:Subject"/>
          <t:FieldURI FieldURI="item:DateTimeReceived"/>
        </t:AdditionalProperties>
      </m:ItemShape>
      <m:IndexedPageItemView MaxEntriesReturned="%d" Offset="%d" BasePoint="Beginning"/>%s
      <m:SortOrder>
        <t:FieldOrder Order="Ascending">
          <t:FieldURI FieldURI="item:DateTimeReceived"/>
        </t:FieldOrder>
      </m:SortOrder>
      <m:ParentFolderIds>
        %s
      </m:ParentFolderIds>
    </m:FindItem>`

// getItemRawMIMESOAPBodyFmt downloads the MIME content of one item.
const getItemRawMIMESOAPBodyFmt = `    <m:GetItem>
      <m:ItemShape>
        <t:BaseShape>IdOnly</t:BaseShape>
        <t:IncludeMimeContent>true</t:IncludeMimeContent>
      </m:ItemShape>
      <m:ItemIds>
        <t:ItemId Id="%s"/>
      </m:ItemIds>
    </m:GetItem>`

// rawItem is any item type returned by FindItem (Message, MeetingRequest,
// ReportItem for NDRs, ...).
type rawItem struct {
	XMLName          xml.Name
	ItemId           ewsItemId `xml:"ItemId"`
	Subject          string    `xml:"Subject"`
	DateTimeReceived string    `xml:"DateTimeReceived"`
}

type rawFindEnvelope struct {
	Body struct {
		Response struct {
			Message struct {
				RootFolder struct {
					IndexedPagingOffset     int  `xml:"IndexedPagingOffset,attr"`
					IncludesLastItemInRange bool `xml:"IncludesLastItemInRange,attr"`
					TotalItemsInView        int  `xml:"TotalItemsInView,attr"`
					Items                   struct {
						List []rawItem `xml:",any"`
					} `xml:"Items"`
				} `xml:"RootFolder"`
			} `xml:"ResponseMessages>FindItemResponseMessage"`
		} `xml:"FindItemResponse"`
	} `xml:"Body"`
}

type rawGetEnvelope struct {
	Body struct {
		Response struct {
			Message struct {
				Items struct {
					List []struct {
						MimeContent string `xml:"MimeContent"`
					} `xml:",any"`
				} `xml:"Items"`
			} `xml:"ResponseMessages>GetItemResponseMessage"`
		} `xml:"GetItemResponse"`
	} `xml:"Body"`
}

// fetchSession implements fetch.Session over EWS.
type fetchSession struct {
	client *EWSClient
	config *Config
	log    *slog.Logger
}

// OpenFetchSession returns a quiet session for the mailbox of the configured
// credentials, or by impersonation for config.Mailbox (unless
// config.MailboxIsHint is set). The credentials are verified (GetFolder on the Inbox) before returning.
func OpenFetchSession(ctx context.Context, config *Config, log *slog.Logger) (fetch.Session, error) {
	if err := PrepareConfig(config); err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return nil, err
	}
	client.maxBody = fetchMaxBody
	if err := verifyClient(ctx, client); err != nil {
		return nil, err
	}
	return &fetchSession{client: client, config: config, log: log}, nil
}

// buildReceivedRestriction returns a Restriction on item:DateTimeReceived, or
// "" when neither bound is set. Values come from time.Time, never from user
// strings.
func buildReceivedRestriction(since, before time.Time) string {
	clause := func(op string, t time.Time) string {
		return fmt.Sprintf(`<t:%s><t:FieldURI FieldURI="item:DateTimeReceived"/><t:FieldURIOrConstant><t:Constant Value="%s"/></t:FieldURIOrConstant></t:%s>`,
			op, t.UTC().Format(time.RFC3339), op)
	}
	var parts []string
	if !since.IsZero() {
		parts = append(parts, clause("IsGreaterThanOrEqualTo", since))
	}
	if !before.IsZero() {
		parts = append(parts, clause("IsLessThan", before))
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return "\n      <m:Restriction>" + parts[0] + "</m:Restriction>"
	default:
		return "\n      <m:Restriction><t:And>" + strings.Join(parts, "") + "</t:And></m:Restriction>"
	}
}

// buildFindPage returns the FindItem body for one page.
func buildFindPage(offset int, c fetch.Criteria) string {
	return fmt.Sprintf(findItemPagedSOAPBodyFmt, fetchPageSize, offset, buildReceivedRestriction(c.Since, c.Before), folderIDXML(c.Folder))
}

// Fetch pages through the folder oldest first, applies the subject filter
// client-side and downloads each message's MIME content with GetItem.
func (s *fetchSession) Fetch(ctx context.Context, c fetch.Criteria, sink fetch.Sink) error {
	delivered, offset, pages := 0, 0, 0
	for {
		resp, err := s.client.SendSOAP(ctx, buildFindPage(offset, c))
		if err != nil {
			return fmt.Errorf("ews FindItem in %s: %w", folderName(c.Folder), err)
		}
		if err := checkResponse("FindItem", resp); err != nil {
			return err
		}
		var env rawFindEnvelope
		if err := xml.Unmarshal(resp, &env); err != nil {
			return fmt.Errorf("ews FindItem: parse response: %w", err)
		}
		pages++
		root := env.Body.Response.Message.RootFolder
		for _, it := range root.Items.List {
			if err := ctx.Err(); err != nil {
				return err
			}
			if c.Max > 0 && delivered >= c.Max {
				return nil
			}
			id := it.ItemId.ID
			if id == "" {
				continue
			}
			if c.SkipKey != nil && c.SkipKey(id) {
				continue
			}
			if !c.SubjectMatches(it.Subject) {
				continue
			}
			var received time.Time
			if t, err := time.Parse(time.RFC3339, it.DateTimeReceived); err == nil {
				received = t.UTC()
			}
			if !c.InRange(received) {
				continue
			}
			raw, err := s.download(ctx, id)
			if err != nil {
				return err
			}
			if err := sink(ctx, fetch.RawMessage{Key: id, Received: received, Raw: raw}); err != nil {
				if errors.Is(err, fetch.ErrStop) {
					return nil
				}
				return err
			}
			delivered++
		}
		n := len(root.Items.List)
		if root.IncludesLastItemInRange || n == 0 {
			s.log.Debug("ews fetch complete", "folder", folderName(c.Folder), "pages", pages, "delivered", delivered)
			return nil
		}
		next := root.IndexedPagingOffset
		if next <= offset {
			next = offset + n
		}
		offset = next
	}
}

// download returns the decoded MIME content of one item.
func (s *fetchSession) download(ctx context.Context, id string) ([]byte, error) {
	resp, err := s.client.SendSOAP(ctx, fmt.Sprintf(getItemRawMIMESOAPBodyFmt, xmlEscape(id)))
	if err != nil {
		return nil, fmt.Errorf("ews GetItem: %w", err)
	}
	if err := checkResponse("GetItem", resp); err != nil {
		return nil, err
	}
	var env rawGetEnvelope
	if err := xml.Unmarshal(resp, &env); err != nil {
		return nil, fmt.Errorf("ews GetItem: parse response (message larger than %d MiB?): %w", fetchMaxBody>>20, err)
	}
	items := env.Body.Response.Message.Items.List
	if len(items) == 0 || items[0].MimeContent == "" {
		return nil, errors.New("ews GetItem: no MIME content returned")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(items[0].MimeContent))
	if err != nil {
		return nil, fmt.Errorf("ews GetItem: decode MIME content: %w", err)
	}
	return raw, nil
}

// Delete moves the item to Deleted Items.
func (s *fetchSession) Delete(ctx context.Context, key string) error {
	return deleteEWSMessage(ctx, s.client, key)
}

func (s *fetchSession) Close() error { return nil }

func folderName(folder string) string {
	if folder == "" {
		return "inbox"
	}
	return folder
}
