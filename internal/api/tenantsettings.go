package api

import "time"

// A tenant's own settings, kept in the store (docs/tenant-settings.md): repo profiles,
// groups, the model policy, keep-going, the desk and the daily budget, in config.yaml's
// shape. They lie over the file per key; only the default tenant has the file under it.
//
//	GET  /v1/tenant-settings          the tenant's settings, what is in force and where
//	                                  each value came from: TenantSettingsDoc
//	POST /v1/tenant-settings/preview  validate a change and show its diff, saving
//	                                  nothing: ConfigChange in, ConfigPreview out
//	PUT  /v1/tenant-settings          validate and save: ConfigChange in,
//	                                  TenantSettingsSaved out
//	POST /v1/tenant-settings/import   what a config.yaml would write, and with DryRun
//	                                  false write it: SettingsImport in, SettingsImported
//	                                  out
//
// Reading is a viewer's; previewing, saving and importing an admin's of the tenant (the
// operator token may do all of it). The desk and workers are refused every one. A save or
// import is refused with 409 when the settings changed since ETag was read, 422 when the
// result would not load, and 428 when it gives agents more power and the paths are not
// all in Confirm (ConfigRefusal, as for the config file).
const (
	PathTenantSettings        = "/v1/tenant-settings"
	PathTenantSettingsPreview = "/v1/tenant-settings/preview"
	PathTenantSettingsImport  = "/v1/tenant-settings/import"
)

// TenantSettingsDoc answers GET /v1/tenant-settings.
type TenantSettingsDoc struct {
	// Tenant is the tenant's slug.
	Tenant string `json:"tenant"`
	// ETag identifies the settings as read: send it back with a change. Version counts
	// their saves; 0 is a tenant that keeps none.
	ETag      string     `json:"etag"`
	Version   int64      `json:"version"`
	Updated   *time.Time `json:"updated,omitempty"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	// File says the default tenant's settings lie over a config file, and names it.
	File string `json:"file,omitempty"`
	// CanWrite says whether this caller may save; Why says what to do when not.
	CanWrite bool   `json:"can_write"`
	Why      string `json:"why,omitempty"`
	// Invalid says the settings do not load over the file as it is now (the file was
	// edited since): the daemon keeps running on the file alone for this tenant.
	Invalid []string `json:"invalid,omitempty"`
	// Raw is the tenant's own document, parsed; Effective is the config in force for the
	// tenant's sections after the file and defaults.
	Raw       map[string]any `json:"raw"`
	Effective map[string]any `json:"effective"`
	// Origins says where each value set came from, by dotted path: "tenant" (the store)
	// or "file". A path in neither has its default.
	Origins  map[string]string        `json:"origins"`
	Defaults ConfigProfile            `json:"defaults"`
	Repos    map[string]ConfigProfile `json:"repos"`
	Groups   map[string]any           `json:"groups"`
	// LegacyProjects is Groups under its old name, kept for one release. Deprecated: read
	// Groups.
	LegacyProjects map[string]any `json:"projects"`
	// Sections describe the form, as for the config file: those a tenant may set.
	Sections []ConfigSection `json:"sections"`
}

// TenantSettingsSaved answers a save: the new etag and what changed.
type TenantSettingsSaved struct {
	ETag    string `json:"etag"`
	Version int64  `json:"version"`
	Diff    string `json:"diff"`
	// Applied says the daemon put the change in force at once (the default tenant's, on
	// the daemon it runs on); another tenant's is used where its work runs.
	Applied    bool   `json:"applied,omitempty"`
	ApplyError string `json:"apply_error,omitempty"`
}

// SettingsImport asks what a config.yaml would write into the tenant's settings. YAML
// is the file's text, read by the client. With DryRun nothing is written; otherwise ETag
// (from a dry run or a read) must still be current, and Confirm names the risky paths
// the person confirmed.
type SettingsImport struct {
	YAML    string   `json:"yaml"`
	DryRun  bool     `json:"dry_run,omitempty"`
	ETag    string   `json:"etag,omitempty"`
	Confirm []string `json:"confirm,omitempty"`
}

// SettingsImported answers an import: the entries it writes (repos.api, groups.core,
// desk ...), the file's sections it leaves to the machine, the diff of the tenant's
// document, what needs confirming, and whether it was written. Changed is false when the
// settings already hold all of it: a second import writes nothing.
type SettingsImported struct {
	ETag    string       `json:"etag"`
	Entries []string     `json:"entries"`
	Skipped []string     `json:"skipped,omitempty"`
	Diff    string       `json:"diff"`
	Risky   []ConfigRisk `json:"risky,omitempty"`
	Changed bool         `json:"changed"`
	Written bool         `json:"written"`
	Applied bool         `json:"applied,omitempty"`
	// ApplyError says why the daemon did not put the default tenant's written settings in
	// force (the config file was edited so they no longer load over it).
	ApplyError string `json:"apply_error,omitempty"`
}
