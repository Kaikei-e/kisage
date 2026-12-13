package host

import (
	"errors"
	"strings"
	"testing"

	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/ownership"
)

func TestValidateSchemaPhysicalDistinctness(t *testing.T) {
	hostPhys := ownership.PhysicalIdentity{DeviceID: 1, Inode: 100, LinkCount: 1}
	targetPhys := ownership.PhysicalIdentity{DeviceID: 1, Inode: 200, LinkCount: 1}
	declPhys := ownership.PhysicalIdentity{DeviceID: 1, Inode: 300, LinkCount: 1}
	distinctPhys := ownership.PhysicalIdentity{DeviceID: 1, Inode: 400, LinkCount: 1}

	resources := []ownership.ResourceBinding{{
		ID:         "res-a",
		TargetPath: "/etc/kisage/target.lkal",
		Physical:   targetPhys,
	}}
	declarations := []fileIdentity{{
		path:     "/etc/kisage/decl.lkal",
		physical: declPhys,
	}}

	cases := []struct {
		name       string
		schemaPhys ownership.PhysicalIdentity
		wantSubstr string
	}{
		{
			name:       "matches-host-config-inode",
			schemaPhys: hostPhys,
			wantSubstr: "distinct from host configuration",
		},
		{
			name:       "matches-target-inode",
			schemaPhys: targetPhys,
			wantSubstr: "distinct from target file",
		},
		{
			name:       "matches-declaration-inode",
			schemaPhys: declPhys,
			wantSubstr: "distinct from declaration file",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSchemaPhysicalDistinctness(
				"/etc/kisage/service.schema.lkal",
				tc.schemaPhys,
				"/etc/kisage/host.json",
				hostPhys,
				resources,
				declarations,
			)
			if err == nil {
				t.Fatal("expected K103 error for matching physical identity")
			}
			var list model.DiagnosticList
			if !errors.As(err, &list) || len(list) != 1 || list[0].Code != model.CodeSchemaCompileError {
				t.Fatalf("expected single K103 DiagnosticList, got %T: %v", err, err)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantSubstr)
			}
		})
	}

	if err := validateSchemaPhysicalDistinctness(
		"/etc/kisage/service.schema.lkal",
		distinctPhys,
		"/etc/kisage/host.json",
		hostPhys,
		resources,
		declarations,
	); err != nil {
		t.Fatalf("expected distinct physical identity to pass, got %v", err)
	}
}
