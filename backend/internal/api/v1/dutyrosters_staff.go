package apiv1

import (
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutyrosters"
)

// toGenDutyRosterStaff converts a roster's rotation to the API type (used by the generated duty roster mapping).
func toGenDutyRosterStaff(staff []dutyrosters.Member) []gen.DutyRosterStaff {
	out := make([]gen.DutyRosterStaff, len(staff))
	for i, m := range staff {
		out[i] = gen.DutyRosterStaff{UserId: mustUUID(m.UserID), Name: m.Name, Position: m.Position}
	}
	return out
}

// optUUIDStrings turns an optional list of ids into strings, in order; nil is an empty list.
func optUUIDStrings(ids *[]openapi_types.UUID) []string {
	if ids == nil {
		return nil
	}
	out := make([]string, len(*ids))
	for i, id := range *ids {
		out[i] = id.String()
	}
	return out
}
