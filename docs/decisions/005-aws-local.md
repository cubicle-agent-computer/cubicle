# 005: AWS integrations and a local stand-in

5 Dec 2026 · Accepted

## Decision
Write the AWS integrations (S3, Secrets Manager, KMS, STS) against the real AWS APIs now, and test them against **moto** running in the local cluster instead of a paid AWS account.

## Why
- **Cost:** the AWS account isn't needed until the Kata and EKS work, and everything else can be proven locally.
- **No SDK:** a 300-line SigV4 client (checked against AWS's published test vectors) keeps the proxy free of dependencies. Adding the AWS SDK for Go would add dozens of modules to a security product.
- **moto, not LocalStack:** moto is Apache-2.0, runs as one container and needs no account or token. Recent LocalStack images need an account token. MinIO would cover S3 only.

## What the stand-in proves, and what it doesn't
It proves that requests are signed and shaped correctly, that the code paths work end to end (Object Lock refuses deletes, KMS keys sign, secrets rotate), and that the Terraform module applies and destroys cleanly. It does **not** prove AWS behaviour: IAM policies aren't enforced, EKS is a stub, and moto 5.2 signs KMS `DIGEST` messages incorrectly (the API detects this and uses `RAW`, but only on a non-AWS endpoint). The first real AWS run still has to repeat `aws-e2e` and `tf-local` against the account.

## Kept for AWS day
IRSA credentials (STS web identity) are implemented but untested, because moto doesn't validate the token. ML-DSA keys stay in a Secret until AWS KMS ML-DSA keys are wired in. `cubicle-api`'s in-memory sandbox map and single replica are unchanged.
