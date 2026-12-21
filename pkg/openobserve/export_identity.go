package openobserve

import (
	"sort"
	"strings"

	o2operator "github.com/openobserve/o2-k8s-operator/v2/api/v1"
)

// IngestionTokenSpecFromServer maps a stored ingestion token to the IngestionToken spec, never with its value.
func IngestionTokenSpecFromServer(t IngestionToken) (o2operator.OpenObserveIngestionTokenSpec, []ExportNote) {
	enabled := t.Enabled
	spec := o2operator.OpenObserveIngestionTokenSpec{Name: t.Name, Description: t.Description, Enabled: &enabled}
	notes := []ExportNote{{Path: []string{"name"}, Comment: "token not exported; add tokenSecretRef to have the operator write it to a Secret, or run o2 ingestion-token get --token-file"}}
	return spec, notes
}

// ServiceAccountSpecFromServer maps a stored service account to the OpenObserveServiceAccount spec, never with its token; customRoles nil leaves them out.
func ServiceAccountSpecFromServer(a ServiceAccount, customRoles []string) (o2operator.OpenObserveServiceAccountSpec, []ExportNote) {
	spec := o2operator.OpenObserveServiceAccountSpec{Email: strings.ToLower(a.Email), FirstName: a.FirstName, LastName: a.LastName}
	if len(customRoles) > 0 {
		spec.CustomRoles = append([]string(nil), customRoles...)
		sort.Strings(spec.CustomRoles)
	}
	notes := []ExportNote{{Path: []string{"email"}, Comment: "token not exported; add tokenSecretRef to have the operator write it to a Secret, or run o2 service-account rotate-token --token-file"}}
	return spec, notes
}

// RoleSpecFromServer maps a stored custom role to the OpenObserveRole spec; org-wide grants are written as the bare resource type.
func RoleSpecFromServer(name, org string, perms []FGAPermission, users []string) o2operator.OpenObserveRoleSpec {
	spec := o2operator.OpenObserveRoleSpec{Name: name}
	wildcard := ":_all_" + org
	for _, p := range perms {
		spec.Permissions = append(spec.Permissions, o2operator.RolePermission{Object: strings.TrimSuffix(p.Object, wildcard), Permission: p.Permission})
	}
	sort.Slice(spec.Permissions, func(i, j int) bool {
		if spec.Permissions[i].Object != spec.Permissions[j].Object {
			return spec.Permissions[i].Object < spec.Permissions[j].Object
		}
		return spec.Permissions[i].Permission < spec.Permissions[j].Permission
	})
	members := sortedLower(users)
	spec.Users = &members
	return spec
}

// GroupSpecFromServer maps a stored group to the OpenObserveGroup spec, with its roles by name.
func GroupSpecFromServer(g FGAGroup) o2operator.OpenObserveGroupSpec {
	members := sortedLower(g.Users)
	spec := o2operator.OpenObserveGroupSpec{Name: g.Name, Users: &members}
	if len(g.Roles) > 0 {
		spec.Roles = append([]string(nil), g.Roles...)
		sort.Strings(spec.Roles)
	}
	return spec
}

// sortedLower is a list of emails in the lowercase form OpenObserve stores, sorted and never nil.
func sortedLower(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, strings.ToLower(s))
	}
	sort.Strings(out)
	return out
}
