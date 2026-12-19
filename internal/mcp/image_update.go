package mcp

import (
	"context"
	"fmt"

	"github.com/lukaskoebe/sandbox-studio/internal/imageref"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A container image's tag can move to a newer build. Studio looks only when the user asks, shows
// the old and the new digest, and installs the one the user saw; the server's tools then go
// through the review of changed definitions, as after any install (docs/mcp.md#container-images).

// ImageUpdate is the image a server runs, and the one its tag means now.
type ImageUpdate struct {
	Image   string       `json:"image" doc:"The image's full name"`
	Tag     string       `json:"tag" doc:"The tag Studio looked up"`
	Newer   bool         `json:"newer" doc:"The tag means another image than the server runs"`
	Current MCPImageInfo `json:"current"`
	Latest  MCPImageInfo `json:"latest"`
}

// CheckImage looks up what the tag of an image server means now.
func (s *Service) CheckImage(ctx context.Context, m store.MCPServer) (ImageUpdate, error) {
	u, _, err := s.checkImage(ctx, m)
	return u, err
}

func (s *Service) checkImage(ctx context.Context, m store.MCPServer) (ImageUpdate, imageref.Image, error) {
	fail := func(err error) (ImageUpdate, imageref.Image, error) { return ImageUpdate{}, imageref.Image{}, err }
	if !IsImage(m) {
		return fail(invalid("%s doesn't run a container image", m.Title))
	}
	p, err := PackageOf(m)
	if err != nil {
		return fail(err)
	}
	r, err := p.imageRef()
	if err != nil {
		return fail(invalid("%v", err))
	}
	if r.Digest != "" {
		return fail(invalid("%s names its image by digest, so there is no newer one to look for: set it up again to run another", m.Title))
	}
	ctx, cancel := context.WithTimeout(ctx, resolveFor)
	defer cancel()
	img, err := s.image(ctx, r, true)
	if err != nil {
		return fail(invalid("%v", err))
	}
	c, err := p.container()
	if err != nil {
		return fail(invalid("%v", err))
	}
	return ImageUpdate{Image: r.Name(), Tag: r.Tag, Newer: img.Digest != m.Install.Integrity,
		Current: *ImageOf(m),
		Latest:  MCPImageInfo{Digest: img.Digest, Size: img.Size, Created: img.Created, Keeps: c.withVolumes(img.Volumes).Volumes}}, img, nil
}

// UpdateImage installs the image a server's tag means now, which must still be digest: the one
// the user saw. The server keeps the image it has until the new one is there.
func (s *Service) UpdateImage(ctx context.Context, m store.MCPServer, digest string) error {
	if s.Installing(m.ID) {
		return ErrInstalling
	}
	u, img, err := s.checkImage(ctx, m)
	if err != nil {
		return err
	}
	if u.Latest.Digest != digest {
		return invalid("%s:%s moved again since you looked: check for a newer image once more", u.Image, u.Tag)
	}
	if !u.Newer && m.Install.Path != "" {
		return invalid("%s runs that image already", m.Title)
	}
	in := *m.Install
	pin(&in, img)
	m.Install = &in
	s.closeServer(m.ID)
	s.setStatus(ctx, m, "installing", fmt.Sprintf("Waiting to install %s", u.Image))
	return s.startInstall(m)
}
