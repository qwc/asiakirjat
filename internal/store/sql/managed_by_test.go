package sql

import (
	"context"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

// The managed-by flag (issue #198) is set only through SetManagedBy. Update is
// what the web UI calls, and a form save must not quietly hand a
// Terraform-managed object back to the UI.
func TestManagedBySurvivesUpdate(t *testing.T) {
	f := newGrantFixture(t)
	ctx := context.Background()
	projects := NewProjectStore(f.db)
	tf := "terraform"

	group := &database.AccessGroup{Name: "writers"}
	if err := f.groups.Create(ctx, group); err != nil {
		t.Fatal(err)
	}

	if err := f.orgs.SetManagedBy(ctx, f.org.ID, &tf); err != nil {
		t.Fatal(err)
	}
	if err := projects.SetManagedBy(ctx, f.project.ID, &tf); err != nil {
		t.Fatal(err)
	}
	if err := f.groups.SetManagedBy(ctx, group.ID, &tf); err != nil {
		t.Fatal(err)
	}

	// Saves that know nothing about the flag, as the UI's do.
	org, _ := f.orgs.GetByID(ctx, f.org.ID)
	org.ManagedBy = nil
	org.Name = "Renamed"
	if err := f.orgs.Update(ctx, org); err != nil {
		t.Fatal(err)
	}
	p, _ := projects.GetByID(ctx, f.project.ID)
	p.ManagedBy = nil
	p.Name = "Renamed"
	if err := projects.Update(ctx, p); err != nil {
		t.Fatal(err)
	}
	g, _ := f.groups.GetByID(ctx, group.ID)
	g.ManagedBy = nil
	g.Description = "changed"
	if err := f.groups.Update(ctx, g); err != nil {
		t.Fatal(err)
	}

	org, _ = f.orgs.GetByID(ctx, f.org.ID)
	p, _ = projects.GetByID(ctx, f.project.ID)
	g, _ = f.groups.GetByID(ctx, group.ID)
	for what, got := range map[string]*string{"org": org.ManagedBy, "project": p.ManagedBy, "group": g.ManagedBy} {
		if got == nil || *got != tf {
			t.Errorf("%s: managed_by = %v after Update, want %q", what, got, tf)
		}
	}

	// Handing it back clears it.
	if err := projects.SetManagedBy(ctx, f.project.ID, nil); err != nil {
		t.Fatal(err)
	}
	p, _ = projects.GetBySlug(ctx, f.project.Slug)
	if p.ManagedBy != nil {
		t.Errorf("project managed_by = %q after release, want nil", *p.ManagedBy)
	}
}
