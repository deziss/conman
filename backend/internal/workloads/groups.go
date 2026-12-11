package workloads

import (
	"context"

	"conman-backend/internal/models"

	"gorm.io/gorm"
)

// GroupSource yields the replica groups the read model adds to the fleet.
type GroupSource interface {
	ReplicaGroups(ctx context.Context) ([]ReplicaGroupRef, error)
}

// WithGroups decorates a FleetSource with the replica groups from Groups. The
// SQLite in-memory fleet and the shared-snapshot fleet both gain groups this
// way, so the read model does not care which one it was given.
type WithGroups struct {
	Source FleetSource
	Groups GroupSource
}

// Fleet implements FleetSource.
func (w WithGroups) Fleet(ctx context.Context) (Fleet, error) {
	f, err := w.Source.Fleet(ctx)
	if err != nil {
		return Fleet{}, err
	}
	refs, err := w.Groups.ReplicaGroups(ctx)
	if err != nil {
		return Fleet{}, err
	}
	f.ReplicaGroups = refs
	return f, nil
}

// DBGroups reads replica_groups. The table is the shared state, so every
// backend instance sees the same groups.
type DBGroups struct {
	DB *gorm.DB
}

// ReplicaGroups implements GroupSource.
func (d DBGroups) ReplicaGroups(ctx context.Context) ([]ReplicaGroupRef, error) {
	var rows []models.ReplicaGroup
	if err := d.DB.WithContext(ctx).Select("namespace", "name", "desired").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ReplicaGroupRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, ReplicaGroupRef{Namespace: r.Namespace, Name: r.Name, Desired: r.Desired})
	}
	return out, nil
}
