package runtime

import (
	"context"
	"fmt"

	"github.com/containerd/containerd/v2/core/snapshots"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"
)

// PruneBuildCache is not available on plain containerd: there is no buildkit
// cache to prune unless the operator opted into the buildkit worker, and the
// agent does not own that worker's storage either way. The capability is
// reported as unsupported, so the UI hides the action instead of failing on it.
func (c *ContainerdProvider) PruneBuildCache(ctx context.Context) (types.BuildCachePruneReport, error) {
	return types.BuildCachePruneReport{}, fmt.Errorf("%w: build cache is a buildkit/docker concept; containerd has no cache store to prune", ErrNotSupported)
}

// defaultSnapshotter is the snapshotter containerd uses when none is named.
const defaultSnapshotter = "overlayfs"

// SystemDiskUsage reports the Docker df shape from containerd:
//   - LayersSize: the snapshotter usage of every snapshot in the watched
//     namespaces (what the unpacked layers occupy on disk);
//   - Images: each image with its content size (manifest, config and layers,
//     walked through the content store by containerd);
//   - Containers and Volumes: the same inventories the list endpoints return.
func (c *ContainerdProvider) SystemDiskUsage(ctx context.Context) (types.DiskUsage, error) {
	var df types.DiskUsage
	watched, err := c.watchedNamespaces(ctx)
	if err != nil {
		return df, err
	}
	snap := c.client.SnapshotService(defaultSnapshotter)
	for _, ns := range watched {
		nctx := nsCtx(ctx, ns)
		err := snap.Walk(nctx, func(ctx context.Context, info snapshots.Info) error {
			usage, err := snap.Usage(ctx, info.Name)
			if err != nil {
				return nil
			}
			df.LayersSize += usage.Size
			return nil
		})
		if err != nil {
			return df, err
		}

		images, err := c.client.ListImages(nctx)
		if err != nil {
			return df, err
		}
		for _, img := range images {
			size, _ := img.Size(nctx)
			df.Images = append(df.Images, &image.Summary{
				ID:       img.Target().Digest.String(),
				RepoTags: []string{img.Name()},
				Size:     size,
				Created:  img.Metadata().CreatedAt.Unix(),
			})
		}
	}

	vols, err := c.ListVolumes(ctx)
	if err != nil {
		return df, err
	}
	for _, v := range vols {
		vv := &volume.Volume{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint, CreatedAt: v.CreatedAt, Labels: v.Labels, Scope: v.Scope}
		if v.UsageData != nil {
			vv.UsageData = &volume.UsageData{Size: v.UsageData.Size, RefCount: v.UsageData.RefCount}
		}
		df.Volumes = append(df.Volumes, vv)
	}

	ctrs, err := c.ListContainers(ctx, true)
	if err != nil {
		return df, err
	}
	for _, ct := range ctrs {
		df.Containers = append(df.Containers, &types.Container{
			ID:    ct.ID,
			Names: []string{"/" + ct.Name},
			Image: ct.Image,
			State: ct.State,
		})
	}
	return df, nil
}
