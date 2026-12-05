# Audit logs and signed receipts: the customer's bucket, customer-managed KMS, Object Lock.

data "aws_caller_identity" "me" {}

resource "aws_kms_key" "cubicle" {
  description         = "${var.name}: audit logs, receipts, EKS secrets"
  enable_key_rotation = true
}

# Receipt signing key: ECC P-384, sign/verify only. The private half never leaves KMS
# (replaces the local PKCS#8 file; see docs/decisions/004-receipts.md).
resource "aws_kms_key" "receipts" {
  description              = "${var.name}: receipt signing (ECDSA P-384)"
  customer_master_key_spec = "ECC_NIST_P384"
  key_usage                = "SIGN_VERIFY"
}

resource "aws_s3_bucket" "audit" {
  bucket_prefix       = "${var.name}-audit-"
  object_lock_enabled = true
}

resource "aws_s3_bucket_versioning" "audit" {
  bucket = aws_s3_bucket.audit.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_object_lock_configuration" "audit" {
  bucket = aws_s3_bucket.audit.id
  rule {
    default_retention {
      mode = "COMPLIANCE"
      days = var.audit_retention_days
    }
  }
  depends_on = [aws_s3_bucket_versioning.audit]
}

resource "aws_s3_bucket_server_side_encryption_configuration" "audit" {
  bucket = aws_s3_bucket.audit.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm     = "aws:kms"
      kms_master_key_id = aws_kms_key.cubicle.arn
    }
    bucket_key_enabled = true
  }
}

resource "aws_s3_bucket_public_access_block" "audit" {
  bucket                  = aws_s3_bucket.audit.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_policy" "audit" {
  bucket = aws_s3_bucket.audit.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "TLSOnly"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = [aws_s3_bucket.audit.arn, "${aws_s3_bucket.audit.arn}/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
  })
  depends_on = [aws_s3_bucket_public_access_block.audit]
}

# Secrets the proxy may inject. Terraform creates the containers only; the customer
# puts the values in (aws secretsmanager put-secret-value), so they never touch state.
resource "aws_secretsmanager_secret" "injected" {
  for_each                = toset(var.secrets)
  name                    = "${var.name}/egress/${each.value}"
  kms_key_id              = aws_kms_key.cubicle.arn
  recovery_window_in_days = var.secret_recovery_days
}
