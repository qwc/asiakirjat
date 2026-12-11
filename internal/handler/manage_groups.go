package handler

import (
	"context"
	"errors"
	"strings"

	"github.com/qwc/asiakirjat/internal/database"
)

// Access groups through the management API (#198).
//
// A group's members are declared with it, but the API owns only the member
// rows it wrote (source "api"). Rows added in the UI or by config.yaml are
// shown as other_members and left alone, the same split config.yaml already
// keeps with the UI. A declared member that the UI added first is adopted; one
// config.yaml declares is refused, since the next startup would fight over it.

type manageGroupMember struct {
	Type       string `json:"type"`
	Identifier string `json:"identifier"`
}

type manageOtherMember struct {
	Type       string `json:"type"`
	Identifier string `json:"identifier"`
	Source     string `json:"source"`
}

type manageGroup struct {
	ID           int64               `json:"id"`
	Name         string              `json:"name"`
	Description  string              `json:"description"`
	Members      []manageGroupMember `json:"members"`
	OtherMembers []manageOtherMember `json:"other_members"`
	GrantCount   int                 `json:"grant_count"`
	ManagedBy    *string             `json:"managed_by"`
}

type manageGroupRequest struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Members     []manageGroupMember `json:"members"`
	ManagedBy   *string             `json:"managed_by"`
}

type memberKey struct{ subjectType, identifier string }

// validate checks a request and returns the trimmed name, the member set and
// managed_by, or a message for a 400.
func (req *manageGroupRequest) validate() (string, []memberKey, string, string) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return "", nil, "", "name is required"
	}
	seen := map[memberKey]bool{}
	members := make([]memberKey, 0, len(req.Members))
	for _, m := range req.Members {
		key := memberKey{m.Type, strings.TrimSpace(m.Identifier)}
		if !database.ValidSubjectType(key.subjectType) {
			return "", nil, "", "member type must be user, ldap_group or oauth2_group"
		}
		if key.identifier == "" {
			return "", nil, "", "every member needs an identifier"
		}
		if seen[key] {
			return "", nil, "", "member " + key.identifier + " is listed twice"
		}
		seen[key] = true
		members = append(members, key)
	}
	managedBy, err := managedByValue(req.ManagedBy)
	if err != nil {
		return "", nil, "", err.Error()
	}
	return name, members, managedBy, ""
}

func (h *Handler) groupToManage(ctx context.Context, g *database.AccessGroup) (manageGroup, error) {
	out := manageGroup{
		ID: g.ID, Name: g.Name, Description: g.Description, ManagedBy: g.ManagedBy,
		Members: []manageGroupMember{}, OtherMembers: []manageOtherMember{},
	}
	members, err := h.accessGroups.ListMembers(ctx, g.ID)
	if err != nil {
		return out, err
	}
	for _, m := range members {
		if m.Source == database.GrantSourceAPI {
			out.Members = append(out.Members, manageGroupMember{m.SubjectType, m.SubjectIdentifier})
		} else {
			out.OtherMembers = append(out.OtherMembers, manageOtherMember{m.SubjectType, m.SubjectIdentifier, m.Source})
		}
	}
	out.GrantCount, err = h.accessGroups.CountGrants(ctx, g.ID)
	return out, err
}

var errMemberOwnedByConfig = errors.New("owned by config.yaml")

// syncGroupMembers makes the API-owned members of a group exactly want. It
// checks for conflicts before writing anything, so a refused request leaves
// the group as it was.
func (h *Handler) syncGroupMembers(ctx context.Context, groupID int64, want []memberKey) (string, error) {
	existing, err := h.accessGroups.ListMembers(ctx, groupID)
	if err != nil {
		return "", err
	}
	have := make(map[memberKey]database.AccessGroupMember, len(existing))
	for _, m := range existing {
		have[memberKey{m.SubjectType, m.SubjectIdentifier}] = m
	}
	wanted := make(map[memberKey]bool, len(want))
	for _, k := range want {
		wanted[k] = true
		if m, ok := have[k]; ok && m.Source == database.GrantSourceConfig {
			return k.identifier, errMemberOwnedByConfig
		}
	}

	for _, k := range want {
		m, ok := have[k]
		switch {
		case !ok:
			err = h.accessGroups.AddMember(ctx, &database.AccessGroupMember{
				GroupID: groupID, SubjectType: k.subjectType, SubjectIdentifier: k.identifier,
				Source: database.GrantSourceAPI,
			})
		case m.Source != database.GrantSourceAPI:
			err = h.accessGroups.SetMemberSource(ctx, m.ID, database.GrantSourceAPI)
		}
		if err != nil {
			return "", err
		}
	}
	for k, m := range have {
		if m.Source == database.GrantSourceAPI && !wanted[k] {
			if err := h.accessGroups.RemoveMember(ctx, m.ID); err != nil {
				return "", err
			}
		}
	}
	return "", nil
}
