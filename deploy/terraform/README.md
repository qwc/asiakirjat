# Terraform module: Asiakirjat on Kubernetes

Deploys one Asiakirjat instance with the plain `kubernetes` provider: a data
volume, an optional ConfigMap and Secret, a single-replica Deployment, a
Service, and an optional Ingress. Works with Terraform and OpenTofu.

- Usage, storage, secrets and ingress notes:
  `internal/docs/builtin/docs/how-to/deploy-kubernetes.md`, also served by
  every instance under the built-in docs.
- A complete example: [`examples/basic`](examples/basic/main.tf).
- All inputs: [`variables.tf`](variables.tf).
