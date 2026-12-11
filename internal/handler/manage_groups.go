package handler

import (
	"context"
	"errors"
	"net/http"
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

// groupMembersByKey indexes a group's member rows by subject.
func (h *Handler) groupMembersByKey(ctx context.Context, groupID int64) (map[memberKey]database.AccessGroupMember, error) {
	existing, err := h.accessGroups.ListMembers(ctx, groupID)
	if err != nil {
		return nil, err
	}
	have := make(map[memberKey]database.AccessGroupMember, len(existing))
	for _, m := range existing {
		have[memberKey{m.SubjectType, m.SubjectIdentifier}] = m
	}
	return have, nil
}

// configOwnedMember names the first declared member that config.yaml owns,
// so a request can be refused before anything about the group is written.
func (h *Handler) configOwnedMember(ctx context.Context, groupID int64, want []memberKey) (string, error) {
	have, err := h.groupMembersByKey(ctx, groupID)
	if err != nil {
		return "", err
	}
	for _, k := range want {
		if m, ok := have[k]; ok && m.Source == database.GrantSourceConfig {
			return k.identifier, errMemberOwnedByConfig
		}
	}
	return "", nil
}

// syncGroupMembers makes the API-owned members of a group exactly want. It
// checks for conflicts before writing anything, so a refused request leaves
// the members as they were.
func (h *Handler) syncGroupMembers(ctx context.Context, groupID int64, want []memberKey) (string, error) {
	if who, err := h.configOwnedMember(ctx, groupID, want); err != nil {
		return who, err
	}
	have, err := h.groupMembersByKey(ctx, groupID)
	if err != nil {
		return "", err
	}
	wanted := make(map[memberKey]bool, len(want))
	for _, k := range want {
		wanted[k] = true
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

func (h *Handler) handleManageListGroups(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	groups, err := h.accessGroups.List(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing access groups", "error", err)
		h.jsonError(w, "Failed to list access groups", http.StatusInternalServerError)
		return
	}
	out := make([]manageGroup, 0, len(groups))
	for i := range groups {
		if name := r.URL.Query().Get("name"); name != "" && groups[i].Name != name {
			continue
		}
		g, err := h.groupToManage(ctx, &groups[i])
		if err != nil {
			h.logger.ErrorContext(ctx, "reading access group", "group_id", groups[i].ID, "error", err)
			h.jsonError(w, "Failed to list access groups", http.StatusInternalServerError)
			return
		}
		out = append(out, g)
	}
	writeManageJSON(w, http.StatusOK, out)
}

func (h *Handler) handleManageGetGroup(w http.ResponseWriter, r *http.Request) {
	group, ok := h.manageGroupFromPath(w, r)
	if ok {
		h.writeManageGroup(w, r, http.StatusOK, group)
	}
}

func (h *Handler) handleManageCreateGroup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req manageGroupRequest
	if err := decodeManageJSON(r, &req); err != nil {
		h.jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	name, members, managedBy, problem := req.validate()
	if problem != "" {
		h.jsonError(w, problem, http.StatusBadRequest)
		return
	}
	if existing, err := h.accessGroups.GetByName(ctx, name); err == nil && existing != nil {
		h.jsonError(w, "an access group with that name already exists; import it instead", http.StatusConflict)
		return
	}
	group := &database.AccessGroup{Name: name, Description: strings.TrimSpace(req.Description)}
	if err := h.accessGroups.Create(ctx, group); err != nil {
		h.logger.ErrorContext(ctx, "creating access group via management API", "error", err)
		h.jsonError(w, "Failed to create access group", http.StatusInternalServerError)
		return
	}
	if !h.applyGroupMembers(w, r, group, members, &managedBy) {
		return
	}
	h.writeManageGroup(w, r, http.StatusCreated, group)
}

func (h *Handler) handleManageUpdateGroup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	group, ok := h.manageGroupFromPath(w, r)
	if !ok {
		return
	}
	var req manageGroupRequest
	if err := decodeManageJSON(r, &req); err != nil {
		h.jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	name, members, managedBy, problem := req.validate()
	if problem != "" {
		h.jsonError(w, problem, http.StatusBadRequest)
		return
	}
	if existing, err := h.accessGroups.GetByName(ctx, name); err == nil && existing != nil && existing.ID != group.ID {
		h.jsonError(w, "another access group already has that name", http.StatusConflict)
		return
	}
	// Refuse before the rename is written, not halfway through.
	if who, err := h.configOwnedMember(ctx, group.ID, members); err != nil {
		h.memberSyncError(w, r, group, who, err)
		return
	}
	group.Name = name
	group.Description = strings.TrimSpace(req.Description)
	if err := h.accessGroups.Update(ctx, group); err != nil {
		h.logger.ErrorContext(ctx, "updating access group via management API", "group_id", group.ID, "error", err)
		h.jsonError(w, "Failed to update access group", http.StatusInternalServerError)
		return
	}
	if !h.applyGroupMembers(w, r, group, members, &managedBy) {
		return
	}
	h.writeManageGroup(w, r, http.StatusOK, group)
}

// handleManageDeleteGroup removes a group. Its grants go with it, so a group
// that still grants access needs ?force=true: the grants may not be
// Terraform's, and revoking someone else's access should not be a side effect.
func (h *Handler) handleManageDeleteGroup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	group, ok := h.manageGroupFromPath(w, r)
	if !ok {
		return
	}
	count, err := h.accessGroups.CountGrants(ctx, group.ID)
	if err != nil {
		h.logger.ErrorContext(ctx, "counting grants for access group", "group_id", group.ID, "error", err)
		h.jsonError(w, "Failed to delete access group", http.StatusInternalServerError)
		return
	}
	if count > 0 && r.URL.Query().Get("force") != "true" {
		h.jsonError(w, "the access group still grants access; remove its grants first or pass force=true", http.StatusConflict)
		return
	}
	if err := h.accessGroups.Delete(ctx, group.ID); err != nil {
		h.logger.ErrorContext(ctx, "deleting access group via management API", "group_id", group.ID, "error", err)
		h.jsonError(w, "Failed to delete access group", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleManageReleaseGroup hands a group back to the web UI, members included:
// rows left with source "api" would belong to nothing that maintains them.
func (h *Handler) handleManageReleaseGroup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	group, ok := h.manageGroupFromPath(w, r)
	if !ok {
		return
	}
	members, err := h.accessGroups.ListMembers(ctx, group.ID)
	if err == nil {
		for _, m := range members {
			if m.Source != database.GrantSourceAPI {
				continue
			}
			if err = h.accessGroups.SetMemberSource(ctx, m.ID, database.GrantSourceManual); err != nil {
				break
			}
		}
	}
	if err == nil {
		err = h.accessGroups.SetManagedBy(ctx, group.ID, nil)
	}
	if err != nil {
		h.logger.ErrorContext(ctx, "releasing access group", "group_id", group.ID, "error", err)
		h.jsonError(w, "Failed to release access group", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// applyGroupMembers reconciles the members and records the flag, writing the
// error response itself when it fails.
func (h *Handler) applyGroupMembers(w http.ResponseWriter, r *http.Request, group *database.AccessGroup, members []memberKey, managedBy *string) bool {
	ctx := r.Context()
	who, err := h.syncGroupMembers(ctx, group.ID, members)
	if err == nil {
		err = h.accessGroups.SetManagedBy(ctx, group.ID, managedBy)
	}
	if err != nil {
		h.memberSyncError(w, r, group, who, err)
		return false
	}
	group.ManagedBy = managedBy
	return true
}

func (h *Handler) memberSyncError(w http.ResponseWriter, r *http.Request, group *database.AccessGroup, who string, err error) {
	if errors.Is(err, errMemberOwnedByConfig) {
		h.jsonError(w, "member "+who+" is declared in config.yaml; remove it there first", http.StatusConflict)
		return
	}
	h.logger.ErrorContext(r.Context(), "writing access group via management API", "group_id", group.ID, "error", err)
	h.jsonError(w, "Failed to write access group members", http.StatusInternalServerError)
}

func (h *Handler) writeManageGroup(w http.ResponseWriter, r *http.Request, code int, group *database.AccessGroup) {
	out, err := h.groupToManage(r.Context(), group)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "reading access group", "group_id", group.ID, "error", err)
		h.jsonError(w, "Failed to read access group", http.StatusInternalServerError)
		return
	}
	writeManageJSON(w, code, out)
}

func (h *Handler) manageGroupFromPath(w http.ResponseWriter, r *http.Request) (*database.AccessGroup, bool) {
	id, ok := pathID(r)
	if !ok {
		h.jsonError(w, "invalid access group id", http.StatusBadRequest)
		return nil, false
	}
	group, err := h.accessGroups.GetByID(r.Context(), id)
	if err != nil || group == nil {
		h.jsonError(w, "access group not found", http.StatusNotFound)
		return nil, false
	}
	return group, true
}
