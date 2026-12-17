# A single instance behind an nginx ingress, with LDAP. Copy this directory,
# set the variables, then: tofu init && tofu apply (or terraform).

terraform {
  required_version = ">= 1.5"

  required_providers {
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = ">= 2.23, < 3.0"
    }
  }
}

provider "kubernetes" {
  config_path    = var.kubeconfig
  config_context = var.kube_context
}

variable "kubeconfig" {
  type    = string
  default = "~/.kube/config"
}

variable "kube_context" {
  type    = string
  default = null
}

variable "admin_password" {
  description = "Initial admin password, at least 12 characters."
  type        = string
  sensitive   = true
}

variable "ldap_bind_password" {
  type      = string
  sensitive = true
}

variable "management_token" {
  description = "Token for the management API, at least 32 characters, e.g. from openssl rand -hex 32. Lets Terraform manage the instance's contents without anyone signing in."
  type        = string
  sensitive   = true
}

module "asiakirjat" {
  source = "../.."
  # From outside this repository:
  # source = "git::https://git.mmo.to/qwc-open/asiakirjat.git//deploy/terraform?ref=v0.10.0"

  name             = "docs"
  namespace        = "docs"
  create_namespace = true
  image            = "git.mmo.to/qwc-open/asiakirjat:v0.10.0"

  storage_size = "20Gi"

  # Everything that is not a secret. Secrets go in secret_env below.
  config_yaml = <<-YAML
    server:
      log_format: "ecs"
      trusted_proxies: "10.0.0.0/8"
    session:
      secure: true
    retention:
      nonsemver_days: 30
    ldap:
      enabled: true
      url: "ldaps://ldap.example.com:636"
      bind_dn: "cn=asiakirjat,ou=services,dc=example,dc=com"
      base_dn: "ou=people,dc=example,dc=com"
      user_filter: "(uid={username})"
      admin_group: "cn=docs-admins,ou=groups,dc=example,dc=com"
      editor_group: "cn=docs-editors,ou=groups,dc=example,dc=com"
  YAML

  secret_env = {
    ASIAKIRJAT_ADMIN_PASSWORD     = var.admin_password
    ASIAKIRJAT_LDAP_BIND_PASSWORD = var.ldap_bind_password
    ASIAKIRJAT_MANAGEMENT_TOKEN   = var.management_token
  }

  ingress = {
    host            = "docs.example.com"
    class_name      = "nginx"
    tls_secret_name = "docs-example-com-tls"
    annotations = {
      # Uploads are up to 100 MB; nginx refuses more than 1 MB by default.
      "nginx.ingress.kubernetes.io/proxy-body-size" = "101m"
      "cert-manager.io/cluster-issuer"              = "letsencrypt"
    }
  }
}

output "url" {
  value = module.asiakirjat.url
}
