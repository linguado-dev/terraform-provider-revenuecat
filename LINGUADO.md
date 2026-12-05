# linguado-dev fork

This fork carries upstream PRs that linguado needs before upstream releases them:

- nmehlei/terraform-provider-revenuecat#11: every product type, and Test Store `title` and `duration`
- nmehlei/terraform-provider-revenuecat#13: package state from a read after create

Branches: `main` mirrors upstream and is never pushed here (upstream's `release.yml` would release
on it). `linguado` is upstream `main` plus those PRs plus this file and `release-linguado.yml`.

Release: push a tag `vX.Y.Z-linguado.N` on `linguado`; `release-linguado.yml` builds and
signs it (key `F0437DD4E05996F0`, secrets `GPG_PRIVATE_KEY` and `PASSPHRASE`). It is not
published on the Terraform Registry: linguado-infra installs `linguado-dev/revenuecat` from a local
mirror that its `scripts/provider-mirror.sh` fills from this release, after checking the signature
and checksums.

When upstream releases both PRs, linguado-infra switches back to `nmehlei/revenuecat` and this fork
is archived.
