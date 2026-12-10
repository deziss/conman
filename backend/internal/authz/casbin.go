package authz

import (
	_ "embed"
	"log"

	"github.com/casbin/casbin/v3"
	"github.com/casbin/casbin/v3/model"
	gormadapter "github.com/casbin/gorm-adapter/v3"
	"gorm.io/gorm"
)

// modelConf is embedded at build time so the enforcer never depends on the
// process's current working directory. Previously this was loaded from the
// relative path "internal/authz/model.conf", which only resolved when the
// server binary happened to be launched with the repo root as cwd — it broke
// under `go test` (which cds into the package directory) and would have
// broken any packaged/installed binary run from a different directory.
//
//go:embed model.conf
var modelConf string

var Enforcer *casbin.Enforcer

func InitCasbin(db *gorm.DB) {
	adapter, err := gormadapter.NewAdapterByDB(db)
	if err != nil {
		log.Fatal("Failed to create casbin adapter:", err)
	}

	m, err := model.NewModelFromString(modelConf)
	if err != nil {
		log.Fatal("Failed to parse casbin model:", err)
	}

	enforcer, err := casbin.NewEnforcer(m, adapter)
	if err != nil {
		log.Fatal("Failed to create casbin enforcer:", err)
	}

	if err := enforcer.LoadPolicy(); err != nil {
		log.Fatal("Failed to load casbin policy:", err)
	}

	Enforcer = enforcer

	// Define default policies if empty (Optional, but good for bootstrapping)
	// admin has all permissions
	Enforcer.AddPolicy("admin", "*", "*")
	// The audit trail is admin-only (see the /activities route in
	// cmd/server/main.go, which requires activities:read). It is covered by the
	// admin wildcard above, but is stated explicitly so the intent survives any
	// future narrowing of the admin role.
	Enforcer.AddPolicy("admin", "activities", "read")
	// viewer has read access to containers
	Enforcer.AddPolicy("viewer", "containers", "read")
	// Read-only visibility for sensitive resource groups. Secret-bearing
	// stack environment retrieval uses a separate object with no viewer grant,
	// and the audit trail is admin-only.
	for _, resource := range []string{"environments", "stacks", "alerts", "scanner", "license", "workloads", "reports"} {
		Enforcer.AddPolicy("viewer", resource, "read")
	}
	// operator has read/write access to containers and read access to the
	// Namespaces (workloads) view. Scale and restart actions reuse the
	// containers object, so workloads stays read-only.
	Enforcer.AddPolicy("operator", "containers", "*")
	Enforcer.AddPolicy("operator", "workloads", "read")
	// Swarm services: viewers read the cluster view, operators also scale,
	// restart and roll back (swarm:write is the operator grant).
	Enforcer.AddPolicy("viewer", "swarm", "read")
	Enforcer.AddPolicy("operator", "swarm", "*")
	// Replica groups: viewers read; operators also create, edit, scale,
	// restart, pause and delete (replicagroups:write is the operator grant).
	Enforcer.AddPolicy("viewer", "replicagroups", "read")
	Enforcer.AddPolicy("operator", "replicagroups", "*")
	Enforcer.SavePolicy()
}

func CheckPermission(sub, obj, act string) (bool, error) {
	return Enforcer.Enforce(sub, obj, act)
}
