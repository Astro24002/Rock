package team

import "testing"

func TestFixedRoles(t *testing.T) {
	for _, values := range [][]Role{nil, {"owner"}, {"admin,developer"}, {RoleAdmin, "owner"}} {
		if r := Roles(values...); r.Valid() || r.CanDeliver() {
			t.Errorf("accepted %v", values)
		}
	}
	if Roles(RoleViewer, RoleRelease, RoleRelease, RoleDeveloper) != Roles(RoleDeveloper, RoleRelease) || Roles(RoleViewer, RoleViewer) != RoleViewer {
		t.Fatal("role union must remove duplicates and redundant viewer rights")
	}
	for _, tc := range []struct {
		value               Role
		dev, admin, release bool
	}{
		{RoleViewer, false, false, false}, {RoleRelease, false, false, true}, {RoleDeveloper, true, false, false}, {RoleAdmin, true, true, false},
		{Roles(RoleRelease, RoleDeveloper), true, false, true}, {Roles(RoleAdmin, RoleRelease), true, true, true}, {Roles(RoleDeveloper, RoleAdmin), true, true, false},
		{Roles(RoleDeveloper, RoleAdmin, RoleRelease), true, true, true},
	} {
		r := tc.value
		if !r.Valid() || r.CanDevelop() != tc.dev || r.Has(RoleAdmin) != tc.admin || r.CanDeploy("normal") != (tc.dev || tc.release) || r.CanDeploy("protected") != tc.release || r.CanDeploy("approval") || r.CanDeploy("") {
			t.Errorf("incorrect permissions: %s", r)
		}
	}
	if Roles(RoleRelease, RoleAdmin) != Roles(RoleAdmin, RoleRelease) {
		t.Fatal("noncanonical role order")
	}
}
