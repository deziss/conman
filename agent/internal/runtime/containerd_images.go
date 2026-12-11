package runtime

import (
	"context"
	"fmt"
	"io"

	"conman-agent/pkg/protocol"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/platforms"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
)

// PullImage pulls ref into the namespace on ctx (or the first watched one)
// using the docker config credentials and the host platform.
func (c *ContainerdProvider) PullImage(ctx context.Context, imageRef string) error {
	ns, err := c.defaultPullNamespace(ctx)
	if err != nil {
		return err
	}
	resolver, err := newRegistryResolver()
	if err != nil {
		return err
	}
	_, err = c.client.Pull(nsCtx(ctx, ns), imageRef,
		containerd.WithResolver(resolver),
		containerd.WithPlatformMatcher(platforms.Default()),
		containerd.WithPullUnpack,
	)
	return err
}

func (c *ContainerdProvider) defaultPullNamespace(ctx context.Context) (string, error) {
	if ns, ok := NamespaceFromContext(ctx); ok {
		return ns, nil
	}
	w, err := c.watchedNamespaces(ctx)
	if err != nil {
		return "", err
	}
	return w[0], nil
}

func (c *ContainerdProvider) PullImageStream(ctx context.Context, imageRef string) (io.ReadCloser, error) {
	return nil, fmt.Errorf("%w: pull progress streaming is not implemented on containerd (image.pull works without it)", ErrNotSupported)
}

// CheckImageUpdate compares the local target digest with the digest the
// registry serves for the tag.
func (c *ContainerdProvider) CheckImageUpdate(ctx context.Context, imageStr string, tag string) (*protocol.ImageUpdate, error) {
	local, err := c.InspectImage(ctx, imageStr)
	if err != nil {
		return nil, err
	}
	return CheckRegistryUpdate(ctx, local.RepoDigests, imageStr, tag)
}

// RegistryDigest returns the digest the registry serves for ref.
func (c *ContainerdProvider) RegistryDigest(ctx context.Context, ref string) (string, error) {
	return RegistryDigestFor(ctx, ref)
}

// InspectImageDetail returns the subset of the Docker image inspect shape that
// containerd knows: names, digests, size and labels.
func (c *ContainerdProvider) InspectImageDetail(ctx context.Context, id string) (types.ImageInspect, error) {
	img, err := c.InspectImage(ctx, id)
	if err != nil {
		return types.ImageInspect{}, err
	}
	return types.ImageInspect{
		ID:          img.ID,
		RepoTags:    img.RepoTags,
		RepoDigests: img.RepoDigests,
		Size:        img.Size,
		Config:      nil,
	}, nil
}

// PruneImages removes images no container in the same namespace references,
// by name or by target digest. Filters are not interpreted: an unreferenced
// image is removed whether or not it has a name, like `docker image prune -a`.
func (c *ContainerdProvider) PruneImages(ctx context.Context, pruneFilters filters.Args) (types.ImagesPruneReport, error) {
	report := types.ImagesPruneReport{}
	watched, err := c.watchedNamespaces(ctx)
	if err != nil {
		return report, err
	}
	for _, ns := range watched {
		nctx := nsCtx(ctx, ns)
		used := map[string]bool{}
		ctrs, err := c.client.Containers(nctx)
		if err != nil {
			return report, err
		}
		for _, ctr := range ctrs {
			info, err := ctr.Info(nctx)
			if err != nil {
				continue
			}
			used[info.Image] = true
		}
		images, err := c.client.ListImages(nctx)
		if err != nil {
			return report, err
		}
		for _, img := range images {
			if used[img.Name()] || used[img.Target().Digest.String()] {
				continue
			}
			size, _ := img.Size(nctx)
			if err := c.client.ImageService().Delete(nctx, img.Name()); err != nil {
				// Another reference or a race keeps it; leave it and keep going.
				continue
			}
			report.ImagesDeleted = append(report.ImagesDeleted, image.DeleteResponse{Untagged: img.Name()})
			report.SpaceReclaimed += uint64(size)
		}
	}
	return report, nil
}
