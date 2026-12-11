output "namespace" {
  description = "Namespace the instance runs in."
  value       = local.namespace
}

output "service_name" {
  description = "Name of the Service in front of the pod."
  value       = kubernetes_service_v1.this.metadata[0].name
}

output "service_port" {
  description = "Port of the Service."
  value       = var.service_port
}

output "data_claim_name" {
  description = "PersistentVolumeClaim holding /app/data. Back this up."
  value       = local.claim_name
}

output "url" {
  description = "URL of the instance, when an ingress is configured."
  value       = var.ingress == null ? null : "${var.ingress.tls_secret_name != null ? "https" : "http"}://${var.ingress.host}${trimsuffix(var.ingress.path, "/")}"
}
