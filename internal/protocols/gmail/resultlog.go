package gmail

import "github.com/ehlo-pl/gomailtesttool/internal/common/logger"

// resultColumns holds the result log columns of each action. testconnect
// defines its own.
var resultColumns = map[string][]string{
	ActionSendMail:          {"Action", "Status", "Mailbox", "To", "Subject"},
	ActionSaveDraft:         {"Action", "Status", "Mailbox", "To", "Subject"},
	ActionListFolders:       {"Action", "Status", "Mailbox", "Label_ID", "Name", "Type", "Total_Messages", "Unread_Messages"},
	ActionListMail:          {"Action", "Status", "Mailbox", "Label", "Subject", "From", "To", "Date", "Message_ID", "Gmail_ID"},
	ActionExportMessages:    {"Action", "Status", "Mailbox", "Result", "Gmail_ID", "File_Path"},
	ActionDeleteMessages:    {"Action", "Status", "Mailbox", "Result", "Gmail_ID"},
	ActionGetEvents:         {"Action", "Status", "Mailbox", "Subject", "Event_ID"},
	ActionGetSchedule:       {"Action", "Status", "Mailbox", "Recipient", "Result"},
	ActionFindTimeSlot:      {"Action", "Status", "Mailbox", "Recipient", "Slot_Start", "Slot_End"},
	ActionSendInvite:        {"Action", "Status", "Mailbox", "Subject", "Start", "End", "Event_ID"},
	ActionTestAuth:          {"Action", "Status", "Mailbox", "Result"},
	ActionExportBearerToken: {"Action", "Status", "Mailbox", "Result"},
}

// newResultLog starts the result log of one action run.
func newResultLog(l logger.Logger, action string) *logger.Results {
	return logger.NewResults(l, action, resultColumns[action])
}
