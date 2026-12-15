package apiv1

// selfOperations are the operations any signed-in institute user may call without a permission, because they only
// touch the caller's own account or the handler checks the caller itself. A contract test keeps this set equal to the
// operations marked x-authenticated in the OpenAPI spec. The middleware refuses every operation that is in none of
// publicOperations, platformOperations, operationAccess and this set (fail closed), so a new operation without an
// access rule is never served.
var selfOperations = map[string]bool{
	"GetMyAccess":       true, // the caller's own permissions, menu and scopes
	"GetMyMfa":          true, // the caller's own two-step sign-in status
	"StartMyMfaSetup":   true, // the caller enrols their own authenticator
	"ConfirmMyMfaSetup": true, // the caller confirms their own authenticator
	"DisableMyMfa":      true, // the caller turns off their own two-step sign-in (needs their password and code)
	"GetMyPreferences":  true, // the caller's own light/dark/system choice
	"SetMyPreferences":  true, // the caller changes their own light/dark/system choice
	"ListMyChildren":    true, // a parent's own linked children; the service reads only the caller's links
	"EndSupportVisit":   true, // a support visitor ends their own visit

	// notifications inbox (FND-16): every query is filtered by the caller's user id
	"ListMyNotifications":        true,
	"MarkAllMyNotificationsRead": true,
	"MarkMyNotificationRead":     true,

	// staff lookup for pickers (decision 0023): names only, staff accounts only, refused to parents and support visits
	"ListColleagues": true,

	// unified search (FND-22): spans modules, so the handler checks each type with the permission, module and scope of its
	// own list operation (ListStudents, ListGuardians, ListSchoolClasses, ListUsers) and leaves out a type the caller may not see
	"Search": true,

	// approvals (FND-20, decision 0022): the approvals service checks that the caller is the requester, an approver of
	// the current step, or a delegate, using the caller's resolved access
	"ListApprovalInbox":        true,
	"ListMyApprovals":          true,
	"GetApproval":              true,
	"ApproveApproval":          true,
	"RejectApproval":           true,
	"CancelApproval":           true,
	"ListApprovalDelegations":  true,
	"CreateApprovalDelegation": true,
	"EndApprovalDelegation":    true,
}

// SelfOperations returns a copy of the set of operations open to any signed-in institute user (for the contract test).
func SelfOperations() map[string]bool {
	out := make(map[string]bool, len(selfOperations))
	for k, v := range selfOperations {
		out[k] = v
	}
	return out
}
