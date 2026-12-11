variable "name" {
  description = "Name of the instance. Every resource is named after it, and it is the default for ASIAKIRJAT_INSTANCE_NAME, so the logs of several instances can be told apart."
  type        = string
  default     = "asiakirjat"

  validation {
    condition     = can(regex("^[a-z0-9]([-a-z0-9]{0,51}[a-z0-9])?$", var.name))
    error_message = "name must be a DNS label of at most 53 characters."
  }
}

variable "namespace" {
  description = "Namespace to deploy into."
  type        = string
}

variable "create_namespace" {
  description = "Create the namespace. Leave false when it is managed elsewhere."
  type        = bool
  default     = false
}

variable "image" {
  description = "Container image, published for linux/amd64 and linux/arm64. Pin a version tag rather than latest, so an upgrade is a reviewed change."
  type        = string
  default     = "git.mmo.to/qwc-open/asiakirjat:latest"
}

variable "image_pull_policy" {
  description = "Image pull policy."
  type        = string
  default     = "IfNotPresent"
}

variable "image_pull_secrets" {
  description = "Names of existing secrets to pull the image with, e.g. for a private registry mirror."
  type        = list(string)
  default     = []
}

variable "config_yaml" {
  description = "Contents of config.yaml, mounted at /app/config.yaml. Leave null to run from defaults and env alone. Keep secrets out of it: use secret_env."
  type        = string
  default     = null
}

variable "env" {
  description = "Plain environment variables, e.g. { ASIAKIRJAT_LOG_FORMAT = \"ecs\" }. They override config_yaml."
  type        = map(string)
  default     = {}
}

variable "secret_env" {
  description = "Secret environment variables, stored in a Secret this module creates, e.g. { ASIAKIRJAT_ADMIN_PASSWORD = \"...\" }. They end up in the Terraform state; use existing_secret_name if that is not acceptable."
  type        = map(string)
  default     = {}
  sensitive   = true
}

variable "existing_secret_name" {
  description = "Name of an existing Secret whose keys are all exposed as environment variables (envFrom), e.g. one managed by External Secrets or sealed-secrets. Its keys must be ASIAKIRJAT_* names."
  type        = string
  default     = null
}

variable "storage_size" {
  description = "Size of the data volume at /app/data: the SQLite database, the uploaded documentation and the search index."
  type        = string
  default     = "10Gi"
}

variable "storage_class_name" {
  description = "Storage class of the data volume. Null uses the cluster default."
  type        = string
  default     = null
}

variable "existing_claim_name" {
  description = "Use an existing PersistentVolumeClaim for /app/data instead of creating one, e.g. when adopting a running installation."
  type        = string
  default     = null
}

variable "resources" {
  description = "Container resource requests and limits."
  type = object({
    requests = optional(map(string), { cpu = "100m", memory = "256Mi" })
    limits   = optional(map(string), { memory = "1Gi" })
  })
  default = {}
}

variable "service_type" {
  description = "Type of the Service in front of the pod."
  type        = string
  default     = "ClusterIP"
}

variable "service_port" {
  description = "Port the Service listens on."
  type        = number
  default     = 80
}

variable "ingress" {
  description = "Ingress to create; null for none. tls_secret_name enables TLS for host with that certificate secret."
  type = object({
    host            = string
    class_name      = optional(string)
    path            = optional(string, "/")
    annotations     = optional(map(string), {})
    tls_secret_name = optional(string)
  })
  default = null
}

variable "labels" {
  description = "Extra labels for every resource."
  type        = map(string)
  default     = {}
}

variable "pod_annotations" {
  description = "Extra annotations for the pod, e.g. for log shippers or Prometheus."
  type        = map(string)
  default     = {}
}

variable "node_selector" {
  description = "Node selector for the pod, e.g. { \"kubernetes.io/arch\" = \"arm64\" }."
  type        = map(string)
  default     = {}
}

variable "tolerations" {
  description = "Tolerations for the pod."
  type = list(object({
    key      = optional(string)
    operator = optional(string, "Equal")
    value    = optional(string)
    effect   = optional(string)
  }))
  default = []
}
