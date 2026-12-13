// Package host loads the protected Linux runtime configuration shared by CLI and MCP.
package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Kaikei-e/LKAL/schema"
	"github.com/Kaikei-e/kisage/cli"
	"github.com/Kaikei-e/kisage/model"
	"github.com/Kaikei-e/kisage/ownership"
	"github.com/Kaikei-e/kisage/protocol"
	"github.com/Kaikei-e/kisage/provider"
	"github.com/Kaikei-e/kisage/scope"
)

const nextActionFixSchemaFile = "fix the schema file referenced by host configuration schemaFile"

// Config is host policy, never part of an LKAL declaration or MCP arguments.
// One runtime serializes all its resources through one store and lock directory.
type Config struct {
	Version        int               `json:"version"`
	Actor          ownership.ActorID `json:"actor"`
	StoreID        ownership.StoreID `json:"storeId"`
	StoreDirectory string            `json:"storeDirectory"`
	LockDirectory  string            `json:"lockDirectory"`
	Resources      []ResourceConfig  `json:"resources"`
}

type ResourceConfig struct {
	ID              ownership.ResourceID `json:"id"`
	ManagementRoot  string               `json:"managementRoot"`
	TargetPath      string               `json:"targetPath"`
	DeviceID        uint64               `json:"deviceId"`
	DeclarationFile string               `json:"declarationFile"`
	SchemaFile      string               `json:"schemaFile,omitempty"`
	Scope           []RuleConfig         `json:"scope"`
}

type RuleConfig struct {
	Path        string   `json:"path"`
	Match       string   `json:"match"`
	Permissions []string `json:"permissions"`
}

// LoadConfig rejects links, special files, unknown fields and unprotected policy.
// The host must also protect ancestor directories and the configuration path's
// injection source; Unix mode checks cannot isolate callers sharing its UID.
func LoadConfig(path string) (*Config, error) {
	cfg, _, err := loadConfigWithIdentity(path)
	return cfg, err
}

func loadConfigWithIdentity(path string) (*Config, ownership.PhysicalIdentity, error) {
	if err := absolutePath(path); err != nil {
		return nil, ownership.PhysicalIdentity{}, err
	}
	meta, raw, err := provider.InspectLocalFile(filepath.Dir(path), path)
	if err != nil {
		// Keep the diagnostic code: exit-code classification depends on it.
		var diag model.Diagnostic
		if errors.As(err, &diag) {
			diag.Reason = fmt.Sprintf("failed to open host configuration %q: %s (path comes from KISAGE_HOST_CONFIG, default /etc/kisage/host.json)", path, diag.Reason)
			return nil, ownership.PhysicalIdentity{}, diag
		}
		return nil, ownership.PhysicalIdentity{}, fmt.Errorf("failed to open host configuration %q: %w (path comes from KISAGE_HOST_CONFIG, default /etc/kisage/host.json)", path, err)
	}
	if err := provider.ValidateLocalFilesystemMagic(meta.FilesystemMagic); err != nil {
		return nil, ownership.PhysicalIdentity{}, err
	}
	if meta.Physical.LinkCount != 1 || meta.Mode.Perm()&0o077 != 0 ||
		(meta.UID != uint32(os.Geteuid()) && meta.UID != 0) || meta.ParentWritableOther || len(meta.UnsupportedXattrs) > 0 {
		return nil, ownership.PhysicalIdentity{}, fmt.Errorf("host configuration must be an owner-only regular file owned by root or the runtime in a protected directory")
	}
	var cfg Config
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return nil, ownership.PhysicalIdentity{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, ownership.PhysicalIdentity{}, fmt.Errorf("trailing host configuration data")
	}
	if cfg.Version != 1 {
		return nil, ownership.PhysicalIdentity{}, fmt.Errorf("unsupported host configuration version %d", cfg.Version)
	}
	if err := ownership.ValidateActorID(cfg.Actor); err != nil {
		return nil, ownership.PhysicalIdentity{}, err
	}
	if err := ownership.ValidateStoreID(cfg.StoreID); err != nil {
		return nil, ownership.PhysicalIdentity{}, err
	}
	for _, p := range []string{cfg.StoreDirectory, cfg.LockDirectory} {
		if err := absolutePath(p); err != nil {
			return nil, ownership.PhysicalIdentity{}, err
		}
	}
	if cfg.StoreDirectory == cfg.LockDirectory {
		return nil, ownership.PhysicalIdentity{}, fmt.Errorf("host configuration StoreDirectory and LockDirectory must be distinct")
	}
	if len(cfg.Resources) == 0 {
		return nil, ownership.PhysicalIdentity{}, fmt.Errorf("host configuration requires at least one resource")
	}
	for _, r := range cfg.Resources {
		if r.SchemaFile == "" {
			continue
		}
		if err := validateSchemaFilePath(r.SchemaFile, path, cfg.Resources); err != nil {
			return nil, ownership.PhysicalIdentity{}, err
		}
	}
	return &cfg, meta.Physical, nil
}

// Runtime owns the repository handle used by all invocations in a process.
type Runtime struct {
	Host *cli.HostEnvironment
	repo *protocol.FileStoreRepository
}

func (r *Runtime) Close() error { return r.repo.Close() }

// Open uses existing state only: missing or corrupt stores never become empty stores.
func Open(configPath string) (*Runtime, error) {
	cfg, reg, bindings, locks, err := prepare(configPath)
	if err != nil {
		return nil, err
	}
	repo, err := protocol.OpenFileStoreRepository(cfg.StoreDirectory)
	if err != nil {
		return nil, err
	}
	prov, err := provider.NewLKALFileProvider(reg)
	if err != nil {
		_ = repo.Close()
		return nil, err
	}
	env, err := cli.NewHostEnvironment(cli.HostEnvironmentConfig{HostActor: cfg.Actor, Registry: reg, DeclarationBindings: bindings, Provider: prov, StoreRepo: repo, Locks: locks})
	if err != nil {
		_ = repo.Close()
		return nil, err
	}
	return &Runtime{Host: env, repo: repo}, nil
}

// InitializeStore is the explicit one-time administrative setup operation. It
// uses the same shared-store lock as execution and never overwrites existing state.
func InitializeStore(configPath string) error {
	cfg, _, _, locks, err := prepare(configPath)
	if err != nil {
		return err
	}
	lease, err := locks.Acquire(cfg.StoreID, cfg.Resources[0].ID)
	if err != nil {
		return err
	}
	defer lease.Unlock()
	repo, err := protocol.InitializeFileStoreRepository(cfg.StoreDirectory, nil)
	if err != nil {
		return err
	}
	return repo.Close()
}

type fileIdentity struct {
	path     string
	physical ownership.PhysicalIdentity
}

type inspectedSchema struct {
	raw      []byte
	physical ownership.PhysicalIdentity
}

func prepare(path string) (*Config, *ownership.ResourceRegistry, []cli.DeclarationBinding, *provider.FileLockManager, error) {
	cfg, hostPhys, err := loadConfigWithIdentity(path)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var resources []ownership.ResourceBinding
	var bindings []cli.DeclarationBinding
	hasSchema := false
	for _, r := range cfg.Resources {
		physical, err := provider.InspectPhysicalIdentity(r.TargetPath)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if r.DeviceID == 0 || physical.DeviceID != r.DeviceID {
			return nil, nil, nil, nil, fmt.Errorf("resource %q device differs from protected registration (configured=%d, observed=%d)", r.ID, r.DeviceID, physical.DeviceID)
		}
		resources = append(resources, ownership.ResourceBinding{ID: r.ID, Provider: ownership.ProviderLKALFile, ManagementRoot: r.ManagementRoot, TargetPath: r.TargetPath, StoreID: cfg.StoreID, Physical: physical})
		sc, err := buildScope(r.Scope)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		binding := cli.DeclarationBinding{DeclarationFile: r.DeclarationFile, Resource: r.ID, Scope: sc}
		if err := binding.Validate(); err != nil {
			return nil, nil, nil, nil, err
		}
		bindings = append(bindings, binding)
		if r.SchemaFile != "" {
			hasSchema = true
		}
	}
	if hasSchema {
		inspectedByPath := make(map[string]inspectedSchema)
		for _, r := range cfg.Resources {
			if r.SchemaFile == "" {
				continue
			}
			if _, ok := inspectedByPath[r.SchemaFile]; ok {
				continue
			}
			raw, schemaPhys, err := inspectSchemaFile(r.SchemaFile)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			inspectedByPath[r.SchemaFile] = inspectedSchema{raw: raw, physical: schemaPhys}
		}
		declIdentities := make([]fileIdentity, 0, len(cfg.Resources))
		for _, r := range cfg.Resources {
			declPhys, err := provider.InspectPhysicalIdentity(r.DeclarationFile)
			if err != nil {
				if errors.Is(err, syscall.ENOENT) {
					continue
				}
				return nil, nil, nil, nil, err
			}
			declIdentities = append(declIdentities, fileIdentity{path: r.DeclarationFile, physical: declPhys})
		}
		for _, r := range cfg.Resources {
			if r.SchemaFile == "" {
				continue
			}
			schemaPhys := inspectedByPath[r.SchemaFile].physical
			if err := validateSchemaPhysicalDistinctness(r.SchemaFile, schemaPhys, path, hostPhys, resources, declIdentities); err != nil {
				return nil, nil, nil, nil, err
			}
		}
		compiledByPath := make(map[string]*schema.Schema, len(inspectedByPath))
		for i, r := range cfg.Resources {
			if r.SchemaFile == "" {
				continue
			}
			compiled, ok := compiledByPath[r.SchemaFile]
			if !ok {
				compiled, err = compileSchema(r.SchemaFile, inspectedByPath[r.SchemaFile].raw)
				if err != nil {
					return nil, nil, nil, nil, err
				}
				compiledByPath[r.SchemaFile] = compiled
			}
			bindings[i].Schema = compiled
		}
	}
	reg, err := ownership.NewResourceRegistry(resources...)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// Startup of a read-only command must not create configuration directories.
	// Provisioning the lock/store directories is an explicit host setup step.
	if _, err := os.Lstat(cfg.LockDirectory); err != nil {
		return nil, nil, nil, nil, err
	}
	locks, err := provider.NewFileLockManager(cfg.LockDirectory)
	return cfg, reg, bindings, locks, err
}

func buildScope(config []RuleConfig) (scope.Scope, error) {
	var rules []scope.Rule
	for _, r := range config {
		var perms scope.PermissionSet
		for _, name := range r.Permissions {
			switch name {
			case "Set":
				perms |= scope.PermissionSet(scope.PermSet)
			case "Delete":
				perms |= scope.PermissionSet(scope.PermDelete)
			case "Own":
				perms |= scope.PermissionSet(scope.PermOwn)
			case "Resolve":
				perms |= scope.PermissionSet(scope.PermResolve)
			default:
				return scope.Scope{}, fmt.Errorf("unknown scope permission %q", name)
			}
		}
		var rule scope.Rule
		var err error
		if r.Match == "root" {
			if r.Path != "" && r.Path != "/" {
				return scope.Scope{}, fmt.Errorf("root scope rule must use path / or an empty path")
			}
			rule, err = scope.NewRootRule(perms)
		} else {
			var p model.Path
			p, err = model.ParsePath(r.Path)
			if err == nil {
				switch r.Match {
				case "exact":
					rule, err = scope.NewExactRule(p, perms)
				case "subtree":
					rule, err = scope.NewSubtreeRule(p, perms)
				default:
					err = fmt.Errorf("unknown scope match %q", r.Match)
				}
			}
		}
		if err != nil {
			return scope.Scope{}, err
		}
		rules = append(rules, rule)
	}
	return scope.New(rules...)
}

func absolutePath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("host paths must be clean absolute paths: %q", path)
	}
	return nil
}

type schemaReadError struct {
	msg   string
	cause error
}

func (e schemaReadError) Error() string { return e.msg }
func (e schemaReadError) Unwrap() error { return e.cause }

func validateSchemaFilePath(schemaPath, configPath string, resources []ResourceConfig) error {
	if err := absolutePath(schemaPath); err != nil {
		return schemaCompileError(schemaPath, err)
	}
	cleanSchema := filepath.Clean(schemaPath)
	if configPath != "" && cleanSchema == filepath.Clean(configPath) {
		return schemaCompileError(schemaPath, fmt.Errorf("schemaFile must be distinct from host configuration %q", configPath))
	}
	for _, r := range resources {
		if r.TargetPath != "" && cleanSchema == filepath.Clean(r.TargetPath) {
			return schemaCompileError(schemaPath, fmt.Errorf("schemaFile must be distinct from targetPath %q", r.TargetPath))
		}
		if r.DeclarationFile != "" && cleanSchema == filepath.Clean(r.DeclarationFile) {
			return schemaCompileError(schemaPath, fmt.Errorf("schemaFile must be distinct from declarationFile %q", r.DeclarationFile))
		}
	}
	return nil
}

func validateSchemaPhysicalDistinctness(
	schemaPath string,
	schemaPhys ownership.PhysicalIdentity,
	configPath string,
	hostPhys ownership.PhysicalIdentity,
	resources []ownership.ResourceBinding,
	declarations []fileIdentity,
) error {
	cleanSchema := filepath.Clean(schemaPath)
	if (configPath != "" && cleanSchema == filepath.Clean(configPath)) || schemaPhys.SamePhysicalFile(hostPhys) {
		return schemaCompileError(schemaPath, fmt.Errorf("schema file must be distinct from host configuration %q", configPath))
	}
	for _, rb := range resources {
		if (rb.TargetPath != "" && cleanSchema == filepath.Clean(rb.TargetPath)) || schemaPhys.SamePhysicalFile(rb.Physical) {
			return schemaCompileError(schemaPath, fmt.Errorf("schema file must be distinct from target file %q", rb.TargetPath))
		}
	}
	for _, decl := range declarations {
		if (decl.path != "" && cleanSchema == filepath.Clean(decl.path)) || schemaPhys.SamePhysicalFile(decl.physical) {
			return schemaCompileError(schemaPath, fmt.Errorf("schema file must be distinct from declaration file %q", decl.path))
		}
	}
	return nil
}

func inspectSchemaFile(schemaPath string) ([]byte, ownership.PhysicalIdentity, error) {
	if err := absolutePath(schemaPath); err != nil {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, err)
	}
	meta, raw, err := provider.InspectLocalFile(filepath.Dir(schemaPath), schemaPath)
	if err != nil {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, err)
	}
	if err := provider.ValidateLocalFilesystemMagic(meta.FilesystemMagic); err != nil {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, err)
	}
	if !meta.Mode.IsRegular() {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, fmt.Errorf("must be a regular file (mode=%v)", meta.Mode))
	}
	if meta.Physical.LinkCount != 1 {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, fmt.Errorf("must not have multiple hardlinks (nlink=%d)", meta.Physical.LinkCount))
	}
	if meta.Mode.Perm()&0o022 != 0 {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, fmt.Errorf("must not be group/world-writable (mode=%04o)", meta.Mode.Perm()))
	}
	if meta.UID != uint32(os.Geteuid()) && meta.UID != 0 {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, fmt.Errorf("must be owned by root or the runtime euid (uid=%d)", meta.UID))
	}
	if meta.ParentWritableOther {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, fmt.Errorf("resides in a group/world-writable directory"))
	}
	if len(meta.UnsupportedXattrs) > 0 {
		return nil, ownership.PhysicalIdentity{}, schemaCompileError(schemaPath, fmt.Errorf("has unsupported extended attributes %v", meta.UnsupportedXattrs))
	}
	return raw, meta.Physical, nil
}

func compileSchema(schemaPath string, raw []byte) (*schema.Schema, error) {
	compiled, err := schema.Compile(schemaPath, raw)
	if err != nil {
		return nil, model.DiagnosticsFromLKAL(model.CodeSchemaCompileError, err, nextActionFixSchemaFile)
	}
	return compiled, nil
}

// schemaCompileError converts read and policy failures into K103 so CLI exit
// classification treats host schema failures as execution errors (exit 1), not
// caller usage errors (exit 64).
func schemaCompileError(schemaPath string, err error) error {
	var diag model.Diagnostic
	if errors.As(err, &diag) {
		return model.DiagnosticsFromLKAL(
			model.CodeSchemaCompileError,
			schemaReadError{
				msg:   fmt.Sprintf("failed to load schema file %q: %s", schemaPath, diag.Reason),
				cause: diag.Cause,
			},
			nextActionFixSchemaFile,
		)
	}
	return model.DiagnosticsFromLKAL(
		model.CodeSchemaCompileError,
		schemaReadError{
			msg:   fmt.Sprintf("failed to load schema file %q: %v", schemaPath, err),
			cause: err,
		},
		nextActionFixSchemaFile,
	)
}
