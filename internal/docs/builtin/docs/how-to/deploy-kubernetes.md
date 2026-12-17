# Deploy on Kubernetes with Terraform

The repository ships a Terraform module in `deploy/terraform`. It deploys one instance on Kubernetes with the plain `kubernetes` provider, and works the same with OpenTofu.

## What It Creates

| Resource | Purpose |
|---|---|
| PersistentVolumeClaim `{name}-data` | `/app/data`: the SQLite database, the uploaded documentation and the search index |
| ConfigMap `{name}-config` | `config.yaml`, mounted at `/app/config.yaml` (only if `config_yaml` is set) |
| Secret `{name}-env` | Secret settings as environment variables (only if `secret_env` is set) |
| Deployment `{name}` | One pod |
| Service `{name}` | In front of the pod, port 80 by default |
| Ingress `{name}` | Optional |
| Namespace | Optional, with `create_namespace = true` |

## Quick Start

`deploy/terraform/examples/basic` is a complete root configuration: LDAP, an nginx ingress with TLS, and the passwords passed in as variables. Copy it, adjust it, then:

```bash
tofu init      # or: terraform init
tofu apply -var admin_password=... -var ldap_bind_password=...
```

From outside the repository, reference the module by tag:

```hcl
module "asiakirjat" {
  source    = "git::https://git.mmo.to/qwc-open/asiakirjat.git//deploy/terraform?ref=v0.10.0"
  namespace = "docs"
  image     = "git.mmo.to/qwc-open/asiakirjat:v0.10.0"
}
```

Pin the image to a version, as above. With `latest`, an upgrade happens whenever the pod restarts, not when you decide.

## Configuration and Secrets

There are three inputs, applied in this order:

1. `config_yaml`: the contents of `config.yaml`, for everything that is not a secret.
2. `env`: plain environment variables. They override the file.
3. `secret_env`: environment variables stored in a Secret. Use it for `ASIAKIRJAT_ADMIN_PASSWORD`, `ASIAKIRJAT_LDAP_BIND_PASSWORD`, `ASIAKIRJAT_OAUTH2_CLIENT_SECRET`, `ASIAKIRJAT_MANAGEMENT_TOKEN` (the token for the [Management API](../reference/management-api.md)), and `ASIAKIRJAT_DB_DSN` when it holds a password.

The names are listed in [Configuration](../reference/configuration.md). Every setting except the list-valued ones (`access`, `project_groups`) has one.

Values in `secret_env` end up in the Terraform state. If that is not acceptable, create the Secret another way (External Secrets, sealed-secrets, by hand) and pass its name as `existing_secret_name`. Every key in it becomes an environment variable, so its keys must be `ASIAKIRJAT_*` names.

The pod restarts when `config_yaml` or `secret_env` changes. A Secret named by `existing_secret_name` is not watched: restart the pod yourself after changing it.

`ASIAKIRJAT_INSTANCE_NAME` defaults to the module's `name`, so the logs of several instances in one log store say which is which. Set it in `env` to override.

## Storage

The volume is `ReadWriteOnce`, and the Deployment runs **one replica** with the `Recreate` strategy, so the old pod lets go of the volume before the new one mounts it. Asiakirjat with SQLite is a single-writer application, and one replica is enough for a team-sized installation.

The pod runs as UID and GID 1000 with `fsGroup: 1000`. Without `fsGroup`, a fresh volume is owned by root, the database cannot be created, and SQLite reports that as `out of memory (14)`.

The claim is protected with `prevent_destroy`. Changing `name`, or switching to `existing_claim_name`, would replace the volume and everything on it, so Terraform refuses the plan instead. To adopt the volume of an existing installation, pass its claim as `existing_claim_name` from the start.

Back up the volume. It holds everything.

## Ingress

```hcl
ingress = {
  host            = "docs.example.com"
  class_name      = "nginx"
  tls_secret_name = "docs-example-com-tls"
  annotations = {
    "nginx.ingress.kubernetes.io/proxy-body-size" = "101m"
  }
}
```

Uploads can be up to 100 MB, and most ingress controllers refuse far less by default. For ingress-nginx, the annotation above raises the limit.

Behind an ingress, set `server.trusted_proxies` to the controller's address range. The request log and rate limiting then see the real client address instead of the controller's.

To serve under a path (`path = "/docs"`), also set `server.base_path` to the same path.

## Health and Shutdown

All three probes use `/healthz`, which answers at the root even with a base path. The startup probe allows five minutes, because startup runs the database migrations and the storage repair. On `SIGTERM` the server stops accepting connections and lets running requests finish.

## Inputs

See `deploy/terraform/variables.tf` for the full list with descriptions. The ones you will usually set:

| Input | Default | |
|---|---|---|
| `namespace` | — | required |
| `name` | `asiakirjat` | names every resource |
| `image` | `git.mmo.to/qwc-open/asiakirjat:latest` | amd64 and arm64 |
| `config_yaml` | `null` | |
| `env` / `secret_env` | `{}` | |
| `existing_secret_name` | `null` | |
| `storage_size` / `storage_class_name` | `10Gi` / cluster default | |
| `existing_claim_name` | `null` | |
| `ingress` | `null` | |
| `resources` | 100m / 256Mi requested, 1Gi limit | |
| `node_selector` / `tolerations` | none | |
