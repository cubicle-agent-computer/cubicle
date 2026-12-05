# Cubicle installs into the customer's own account and VPC. Nothing here calls home.

variable "name" {
  description = "Install name, used to prefix every resource."
  type        = string
  default     = "cubicle"
}

variable "region" {
  description = "AWS region."
  type        = string
  default     = "us-east-1"
}

variable "vpc_id" {
  description = "Existing VPC to install into (the customer's)."
  type        = string
}

variable "private_subnet_ids" {
  description = "Private subnets for the cluster and sandbox nodes (at least two AZs)."
  type        = list(string)
}

variable "kubernetes_version" {
  description = "EKS Kubernetes version."
  type        = string
  default     = "1.34"
}

variable "sandbox_instance_type" {
  description = "Sandbox node type. m8i/c8i support nested virtualization, which Kata needs without bare metal."
  type        = string
  default     = "m8i.xlarge"
}

variable "sandbox_nodes" {
  description = "Sandbox node group size."
  type        = object({ min = number, desired = number, max = number })
  default     = { min = 1, desired = 2, max = 4 }
}

variable "audit_retention_days" {
  description = "Object Lock retention for audit logs and receipts (compliance mode: nobody can delete early, including us)."
  type        = number
  default     = 365
}

variable "secret_recovery_days" {
  description = "Days a destroyed secret stays recoverable (7-30). 0 deletes at once, so the name can be reused (test installs)."
  type        = number
  default     = 30
}

variable "secrets" {
  description = "Names of the secrets the egress proxy may inject (values are set by the customer, never in Terraform)."
  type        = list(string)
  default     = []
}
