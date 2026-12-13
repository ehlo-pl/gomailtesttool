package ews

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Appointment is a calendar item created by CreateAppointment.
type Appointment struct {
	Subject  string
	Body     string // plain text
	Location string
	Start    time.Time
	End      time.Time
	// ShowAs is the LegacyFreeBusyStatus: Busy (default), Tentative, OOF,
	// Free or WorkingElsewhere.
	ShowAs string
	// Attendees, when set, turn the appointment into a meeting and send
	// invitations to them.
	Attendees []string
}

// ItemRef identifies an EWS item.
type ItemRef struct {
	ID        string `json:"id"`
	ChangeKey string `json:"change_key,omitempty"`
}

// createAppointmentSOAPBodyFmt creates a calendar item.
// Args: SendMeetingInvitations, subject, body, start, end, LegacyFreeBusyStatus,
// location XML, attendees XML.
const createAppointmentSOAPBodyFmt = `    <m:CreateItem SendMeetingInvitations="%s">
      <m:SavedItemFolderId>
        <t:DistinguishedFolderId Id="calendar"/>
      </m:SavedItemFolderId>
      <m:Items>
        <t:CalendarItem>
          <t:Subject>%s</t:Subject>
          <t:Body BodyType="Text">%s</t:Body>
          <t:ReminderIsSet>false</t:ReminderIsSet>
          <t:Start>%s</t:Start>
          <t:End>%s</t:End>
          <t:LegacyFreeBusyStatus>%s</t:LegacyFreeBusyStatus>%s%s
        </t:CalendarItem>
      </m:Items>
    </m:CreateItem>`

var showAsValues = map[string]string{
	"":                 "Busy",
	"busy":             "Busy",
	"tentative":        "Tentative",
	"oof":              "OOF",
	"free":             "Free",
	"workingelsewhere": "WorkingElsewhere",
}

// buildAppointmentBody returns the CreateItem body for a.
func buildAppointmentBody(a Appointment) (string, error) {
	if strings.TrimSpace(a.Subject) == "" {
		return "", errors.New("ews appointment: subject is required")
	}
	if a.Start.IsZero() || !a.End.After(a.Start) {
		return "", errors.New("ews appointment: a start before the end is required")
	}
	showAs, ok := showAsValues[strings.ToLower(a.ShowAs)]
	if !ok {
		return "", fmt.Errorf("ews appointment: unknown show-as %q", a.ShowAs)
	}
	invitations := "SendToNone"
	attendees := ""
	if len(a.Attendees) > 0 {
		invitations = "SendToAllAndSaveCopy"
		attendees = "\n          <t:RequiredAttendees>\n" + buildAttendeesXML(a.Attendees) + "          </t:RequiredAttendees>"
	}
	location := ""
	if a.Location != "" {
		location = "\n          <t:Location>" + xmlEscape(a.Location) + "</t:Location>"
	}
	return fmt.Sprintf(createAppointmentSOAPBodyFmt, invitations, xmlEscape(a.Subject), xmlEscape(a.Body),
		ewsDateTime(a.Start), ewsDateTime(a.End), showAs, location, attendees), nil
}

type createdItemEnvelope struct {
	Body struct {
		Response struct {
			Message struct {
				Items struct {
					List []struct {
						ItemId ewsItemId `xml:"ItemId"`
					} `xml:",any"`
				} `xml:"Items"`
			} `xml:"ResponseMessages>CreateItemResponseMessage"`
		} `xml:"CreateItemResponse"`
	} `xml:"Body"`
}

// CreateAppointment creates a calendar item in the mailbox of the configured
// credentials and returns its id. Without attendees no invitation is sent.
func CreateAppointment(ctx context.Context, config *Config, a Appointment) (ItemRef, error) {
	if err := PrepareConfig(config); err != nil {
		return ItemRef{}, err
	}
	body, err := buildAppointmentBody(a)
	if err != nil {
		return ItemRef{}, err
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return ItemRef{}, err
	}
	resp, err := client.SendSOAP(ctx, body)
	if err != nil {
		return ItemRef{}, fmt.Errorf("ews CreateItem (calendar): %w", err)
	}
	if err := checkResponse("CreateItem", resp); err != nil {
		return ItemRef{}, err
	}
	var env createdItemEnvelope
	if err := xml.Unmarshal(resp, &env); err != nil {
		return ItemRef{}, fmt.Errorf("ews CreateItem: parse response: %w", err)
	}
	items := env.Body.Response.Message.Items.List
	if len(items) == 0 || items[0].ItemId.ID == "" {
		return ItemRef{}, errors.New("ews CreateItem: no item id returned")
	}
	return ItemRef{ID: items[0].ItemId.ID, ChangeKey: items[0].ItemId.ChangeKey}, nil
}

// DeleteItem removes an item. hard=true deletes it permanently, otherwise it
// is moved to Deleted Items. For meetings organized by the mailbox,
// cancellations are sent to the attendees.
func DeleteItem(ctx context.Context, config *Config, id string, hard bool) error {
	if id == "" {
		return errors.New("ews DeleteItem: item id is required")
	}
	if err := PrepareConfig(config); err != nil {
		return err
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return err
	}
	deleteType := "MoveToDeletedItems"
	if hard {
		deleteType = "HardDelete"
	}
	body := fmt.Sprintf(`<m:DeleteItem DeleteType="%s" SendMeetingCancellations="SendToAllAndSaveCopy" AffectedTaskOccurrences="AllOccurrences"><m:ItemIds><t:ItemId Id="%s"/></m:ItemIds></m:DeleteItem>`,
		deleteType, xmlEscape(id))
	resp, err := client.SendSOAP(ctx, body)
	if err != nil {
		return fmt.Errorf("ews DeleteItem: %w", err)
	}
	return checkResponse("DeleteItem", resp)
}
