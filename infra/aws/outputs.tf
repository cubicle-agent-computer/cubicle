output "cluster_name" { value = aws_eks_cluster.this.name }
output "audit_bucket" { value = aws_s3_bucket.audit.bucket }
output "receipt_key_arn" { value = aws_kms_key.receipts.arn }
output "api_role_arn" { value = aws_iam_role.api.arn }
output "egress_role_arn" { value = aws_iam_role.egress.arn }
output "secret_arns" { value = { for k, s in aws_secretsmanager_secret.injected : k => s.arn } }
