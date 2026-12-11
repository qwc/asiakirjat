locals {
  selector_labels = {
    "app.kubernetes.io/name"     = "asiakirjat"
    "app.kubernetes.io/instance" = var.name
  }
  labels = merge(var.labels, local.selector_labels, {
    "app.kubernetes.io/managed-by" = "terraform"
  })

  namespace = var.create_namespace ? kubernetes_namespace_v1.this[0].metadata[0].name : var.namespace

  # The keys of secret_env are variable names, not secrets.
  secret_keys = nonsensitive(toset(keys(var.secret_env)))
  # The instance is named in its logs unless env says otherwise.
  env = merge({ ASIAKIRJAT_INSTANCE_NAME = var.name }, var.env)

  claim_name = var.existing_claim_name != null ? var.existing_claim_name : kubernetes_persistent_volume_claim_v1.data[0].metadata[0].name

  # A changed config or secret restarts the pod; neither is re-read at runtime.
  config_checksum = sha256(join("\n", [
    var.config_yaml == null ? "" : var.config_yaml,
    nonsensitive(sha256(jsonencode(var.secret_env))),
  ]))
}

resource "kubernetes_namespace_v1" "this" {
  count = var.create_namespace ? 1 : 0

  metadata {
    name   = var.namespace
    labels = var.labels
  }
}

resource "kubernetes_config_map_v1" "config" {
  count = var.config_yaml != null ? 1 : 0

  metadata {
    name      = "${var.name}-config"
    namespace = local.namespace
    labels    = local.labels
  }

  data = {
    "config.yaml" = var.config_yaml
  }
}

resource "kubernetes_secret_v1" "env" {
  count = length(local.secret_keys) > 0 ? 1 : 0

  metadata {
    name      = "${var.name}-env"
    namespace = local.namespace
    labels    = local.labels
  }

  data = var.secret_env
}

resource "kubernetes_persistent_volume_claim_v1" "data" {
  count = var.existing_claim_name == null ? 1 : 0

  metadata {
    name      = "${var.name}-data"
    namespace = local.namespace
    labels    = local.labels
  }

  spec {
    access_modes       = ["ReadWriteOnce"]
    storage_class_name = var.storage_class_name

    resources {
      requests = {
        storage = var.storage_size
      }
    }
  }

  # Some storage classes bind only once a pod uses the claim.
  wait_until_bound = false

  lifecycle {
    # The volume holds the database and every upload. Renaming the instance
    # or switching to existing_claim_name would replace it; refuse instead.
    prevent_destroy = true
  }
}

resource "kubernetes_deployment_v1" "this" {
  metadata {
    name      = var.name
    namespace = local.namespace
    labels    = local.labels
  }

  spec {
    # One replica: SQLite and the on-disk documentation live on a
    # ReadWriteOnce volume, and Recreate lets the old pod release it before
    # the new one mounts it.
    replicas = 1

    strategy {
      type = "Recreate"
    }

    selector {
      match_labels = local.selector_labels
    }

    template {
      metadata {
        labels = local.labels
        annotations = merge(var.pod_annotations, {
          "asiakirjat/config-checksum" = local.config_checksum
        })
      }

      spec {
        node_selector = var.node_selector
        # The application never talks to the Kubernetes API.
        automount_service_account_token = false

        dynamic "image_pull_secrets" {
          for_each = var.image_pull_secrets
          content {
            name = image_pull_secrets.value
          }
        }

        dynamic "toleration" {
          for_each = var.tolerations
          content {
            key      = toleration.value.key
            operator = toleration.value.operator
            value    = toleration.value.value
            effect   = toleration.value.effect
          }
        }

        # The image runs as 1000:1000. A fresh volume is root-owned, and
        # without fsGroup the database cannot be created; SQLite reports
        # that as "out of memory (14)".
        security_context {
          run_as_user     = 1000
          run_as_group    = 1000
          fs_group        = 1000
          run_as_non_root = true

          seccomp_profile {
            type = "RuntimeDefault"
          }
        }

        container {
          name              = "asiakirjat"
          image             = var.image
          image_pull_policy = var.image_pull_policy

          port {
            name           = "http"
            container_port = 8080
          }

          dynamic "env" {
            for_each = local.env
            content {
              name  = env.key
              value = env.value
            }
          }

          dynamic "env" {
            for_each = local.secret_keys
            content {
              name = env.value
              value_from {
                secret_key_ref {
                  name = kubernetes_secret_v1.env[0].metadata[0].name
                  key  = env.value
                }
              }
            }
          }

          dynamic "env_from" {
            for_each = var.existing_secret_name != null ? [var.existing_secret_name] : []
            content {
              secret_ref {
                name = env_from.value
              }
            }
          }

          volume_mount {
            name       = "data"
            mount_path = "/app/data"
          }

          dynamic "volume_mount" {
            for_each = var.config_yaml != null ? [1] : []
            content {
              name       = "config"
              mount_path = "/app/config.yaml"
              sub_path   = "config.yaml"
              read_only  = true
            }
          }

          resources {
            requests = var.resources.requests
            limits   = var.resources.limits
          }

          security_context {
            allow_privilege_escalation = false
            capabilities {
              drop = ["ALL"]
            }
          }

          # /healthz is served at the root even with a base path. Startup
          # runs the migrations and the storage repair, which can take a
          # while on a large installation.
          startup_probe {
            http_get {
              path = "/healthz"
              port = "http"
            }
            period_seconds    = 5
            failure_threshold = 60
          }

          readiness_probe {
            http_get {
              path = "/healthz"
              port = "http"
            }
            period_seconds = 10
          }

          liveness_probe {
            http_get {
              path = "/healthz"
              port = "http"
            }
            period_seconds    = 30
            failure_threshold = 3
          }
        }

        volume {
          name = "data"
          persistent_volume_claim {
            claim_name = local.claim_name
          }
        }

        dynamic "volume" {
          for_each = var.config_yaml != null ? [1] : []
          content {
            name = "config"
            config_map {
              name = kubernetes_config_map_v1.config[0].metadata[0].name
            }
          }
        }
      }
    }
  }
}

resource "kubernetes_service_v1" "this" {
  metadata {
    name      = var.name
    namespace = local.namespace
    labels    = local.labels
  }

  spec {
    type     = var.service_type
    selector = local.selector_labels

    port {
      name        = "http"
      port        = var.service_port
      target_port = "http"
    }
  }
}

resource "kubernetes_ingress_v1" "this" {
  count = var.ingress != null ? 1 : 0

  metadata {
    name        = var.name
    namespace   = local.namespace
    labels      = local.labels
    annotations = var.ingress.annotations
  }

  spec {
    ingress_class_name = var.ingress.class_name

    dynamic "tls" {
      for_each = var.ingress.tls_secret_name != null ? [var.ingress.tls_secret_name] : []
      content {
        hosts       = [var.ingress.host]
        secret_name = tls.value
      }
    }

    rule {
      host = var.ingress.host
      http {
        path {
          path      = var.ingress.path
          path_type = "Prefix"
          backend {
            service {
              name = kubernetes_service_v1.this.metadata[0].name
              port {
                name = "http"
              }
            }
          }
        }
      }
    }
  }
}
