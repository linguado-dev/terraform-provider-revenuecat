# linguado-dev fork

This fork carries upstream PRs that linguado needs before upstream releases them:

- nmehlei/terraform-provider-revenuecat#11: every product type, and Test Store `title` and `duration`
- nmehlei/terraform-provider-revenuecat#13: package state from a read after create
- `revenuecat_test_store_prices` (fork-only so far): Test Store prices, through endpoints
  RevenueCat has not published yet

Branches: `main` mirrors upstream and is never pushed here (upstream's `release.yml` would release
on it). `linguado` is upstream `main` plus those PRs plus this file and `release-linguado.yml`.

Release: push a tag `vX.Y.Z-linguado.N` on `linguado`; `release-linguado.yml` builds and
signs it (key `F0437DD4E05996F0`, secrets `GPG_PRIVATE_KEY` and `PASSPHRASE`), and the Registry
publishes it as `linguado-dev/revenuecat`.

When upstream releases all three, linguado-infra switches back to `nmehlei/revenuecat` and this fork
is archived.
