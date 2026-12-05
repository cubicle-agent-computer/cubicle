# infra/aws: Cubicle in the customer's AWS account

One module, applied by the customer into their own account and VPC. No vendor control plane, no cross-account role.

Creates: a private-endpoint EKS cluster (secrets encrypted with a customer KMS key, control-plane audit logs on), a tainted sandbox node group (IMDSv2 only, hop limit 1, encrypted disks), an Object Lock (compliance mode) S3 bucket for audit logs and receipts, a KMS ECC P-384 key for signing receipts, Secrets Manager containers for injected secrets, and IRSA roles: the API can append logs and sign; only the egress proxy can read secrets; sandboxes get no AWS identity.

```bash
terraform init
terraform apply -var vpc_id=vpc-... -var 'private_subnet_ids=["subnet-a","subnet-b"]' -var 'secrets=["GH_TOKEN"]'
aws secretsmanager put-secret-value --secret-id cubicle/egress/GH_TOKEN --secret-string ...
```

**Status:** `terraform fmt` and `terraform validate` pass (provider pinned in `.terraform.lock.hcl`). `make tf-local` applies all 23 resources to the local AWS stand-in (moto), checks Object Lock, the KMS key spec, the secret and the IRSA roles, then destroys them. Not yet applied to real AWS: apply, the Kata/nested-virtualization node setting, the in-cluster manifests (Helm) and apply-and-teardown in CI wait for the AWS account. `make tf-check` runs `fmt` and, once the provider is installed, `validate`.
