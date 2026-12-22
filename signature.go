package main

import (
	"context"
	"errors"
	"strings"
)

// Releases are signed by the workflow that builds them (Sigstore keyless: there is no key to leak
// or rotate). The panel holds the Docker socket, so before replacing itself it checks that the
// image it downloaded was published by that workflow and by nothing else.

const (
	officialImage = "ghcr.io/kumarroushan9234/oss-railway"
	// cosign v3.1.7, pinned by digest so the verifier can't be swapped under us. Keep it on the
	// same major version as the one .github/workflows/ci.yml signs with.
	cosignImage   = "ghcr.io/sigstore/cosign/cosign@sha256:14c59b6bf8c81a92558aef3628978860e0ca4997797cff8d1bb363d61266134d"
	releaseSigner = "https://github.com/KumarRoushan9234/OSS-Railway/.github/workflows/ci.yml@refs/heads/main"
	releaseIssuer = "https://token.actions.githubusercontent.com"
)

var errUnsigned = errors.New("the downloaded version has no valid release signature, so it was not installed; a release may still be publishing, try again in a few minutes")

// isOfficialImage reports whether the image comes from this project's registry. A panel started
// from another image was chosen by the server's owner, and there is no signature to expect.
func isOfficialImage(image string) bool {
	rest, ok := strings.CutPrefix(image, officialImage)
	return ok && (rest == "" || rest[0] == ':' || rest[0] == '@')
}

// releaseDigests picks the official registry's digests out of an image's RepoDigests.
func releaseDigests(repoDigests string) []string {
	var out []string
	for _, ref := range strings.Fields(repoDigests) {
		if strings.HasPrefix(ref, officialImage+"@sha256:") {
			out = append(out, ref)
		}
	}
	return out
}

func verifyArgs(ref string) []string {
	return []string{"run", "--rm", cosignImage, "verify",
		"--certificate-identity", releaseSigner, "--certificate-oidc-issuer", releaseIssuer, ref}
}

// verifyRelease fails unless the local image is one the release workflow signed.
func (a *App) verifyRelease(ctx context.Context, id string) error {
	digests, err := docker(ctx, "image", "inspect", "-f", `{{range .RepoDigests}}{{println .}}{{end}}`, id)
	if err != nil {
		return err
	}
	for _, ref := range releaseDigests(digests) {
		if _, err = docker(ctx, verifyArgs(ref)...); err == nil {
			return nil
		}
		a.log.Warn("release signature check failed", "image", ref, "err", err)
	}
	return errUnsigned
}
