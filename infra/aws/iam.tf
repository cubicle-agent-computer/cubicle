# Workload roles via IRSA. Least privilege: the API writes audit logs and signs receipts;
# only the egress proxy can read injected secrets. Sandboxes get no AWS role at all.

locals {
  oidc = replace(aws_iam_openid_connect_provider.eks.url, "https://", "")
}

data "aws_iam_policy_document" "irsa" {
  for_each = {
    api    = "system:serviceaccount:cubicle-system:cubicle-api"
    egress = "system:serviceaccount:cubicle-system:egress"
  }
  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = [aws_iam_openid_connect_provider.eks.arn]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.oidc}:sub"
      values   = [each.value]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.oidc}:aud"
      values   = ["sts.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "api" {
  name               = "${var.name}-api"
  assume_role_policy = data.aws_iam_policy_document.irsa["api"].json
}

resource "aws_iam_role_policy" "api" {
  role = aws_iam_role.api.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      # Append-only: put and read, no delete (Object Lock enforces it as well).
      { Effect = "Allow", Action = ["s3:PutObject", "s3:GetObject", "s3:ListBucket"], Resource = [aws_s3_bucket.audit.arn, "${aws_s3_bucket.audit.arn}/*"] },
      { Effect = "Allow", Action = ["kms:GenerateDataKey", "kms:Decrypt"], Resource = aws_kms_key.cubicle.arn },
      { Effect = "Allow", Action = ["kms:Sign", "kms:GetPublicKey"], Resource = aws_kms_key.receipts.arn },
    ]
  })
}

resource "aws_iam_role" "egress" {
  name               = "${var.name}-egress"
  assume_role_policy = data.aws_iam_policy_document.irsa["egress"].json
}

resource "aws_iam_role_policy" "egress" {
  count = length(var.secrets) > 0 ? 1 : 0
  role  = aws_iam_role.egress.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      { Effect = "Allow", Action = ["secretsmanager:GetSecretValue"], Resource = [for s in aws_secretsmanager_secret.injected : s.arn] },
      { Effect = "Allow", Action = ["kms:Decrypt"], Resource = aws_kms_key.cubicle.arn },
    ]
  })
}
