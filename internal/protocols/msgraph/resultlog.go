package msgraph

import "github.com/ehlo-pl/gomailtesttool/internal/common/logger"

// resultColumns holds the result log columns of each action. testconnect and
// testauth define their own.
var resultColumns = map[string][]string{
	ActionGetEvents:       {"Action", "Status", "Mailbox", "Subject", "Event_ID"},
	ActionSendMail:        {"Action", "Status", "Mailbox", "To", "Cc", "Bcc", "Subject", "Body_Type", "Attachment_Count"},
	ActionSaveDraft:       {"Action", "Status", "Mailbox", "To", "Cc", "Bcc", "Subject", "Body_Type", "Attachment_Count"},
	ActionSendInvite:      {"Action", "Status", "Mailbox", "Subject", "Start", "End", "Event_ID"},
	ActionRespondMeeting:  {"Action", "Status", "Mailbox", "Event_ID", "Response"},
	ActionListFolders:     {"Action", "Status", "Mailbox", "Name", "Total_Items", "Unread_Items", "Child_Folders", "Error"},
	ActionListMail:        {"Action", "Status", "Mailbox", "Folder", "Subject", "From", "To", "Received", "Message_ID"},
	ActionGetSchedule:     {"Action", "Status", "Mailbox", "Recipient", "Start", "Availability"},
	ActionFindTimeSlot:    {"Action", "Status", "Mailbox", "Recipient", "Slot_Start", "Slot_End"},
	ActionExportInbox:     {"Action", "Status", "Mailbox", "Result", "Export_Dir"},
	ActionSearchAndExport: {"Action", "Status", "Mailbox", "Result", "Message_ID"},
	ActionExportMessages:  {"Action", "Status", "Mailbox", "Result", "Message_ID", "File_Path"},
	ActionRemoveMessages:  {"Action", "Status", "Mailbox", "Result", "Message_ID", "File_Path"},
}

// newResultLog starts the result log of one action run.
func newResultLog(l logger.Logger, action string) *logger.Results {
	return logger.NewResults(l, action, resultColumns[action])
}
