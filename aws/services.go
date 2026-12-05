package aws

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"net/url"
	"strings"
)

// ---- S3 (path-style, so it works the same on AWS and on compatible endpoints) ----

func (c *Config) objectURL(bucket, key string) string {
	return c.host("s3") + "/" + bucket + "/" + uriEncode(key, true)
}

// PutObject uploads with a SHA-256 checksum (required for Object Lock buckets).
func (c *Config) PutObject(ctx context.Context, bucket, key string, body []byte, contentType string) (string, error) {
	sum := sha256.Sum256(body)
	_, h, err := c.do(ctx, "s3", "PUT", c.objectURL(bucket, key), body, map[string]string{
		"Content-Type": contentType, "X-Amz-Checksum-Sha256": base64.StdEncoding.EncodeToString(sum[:]),
		"X-Amz-Sdk-Checksum-Algorithm": "SHA256"})
	if err != nil {
		return "", err
	}
	return h.Get("X-Amz-Version-Id"), nil
}

func (c *Config) GetObject(ctx context.Context, bucket, key string) ([]byte, error) {
	b, _, err := c.do(ctx, "s3", "GET", c.objectURL(bucket, key), nil, nil)
	return b, err
}

// DeleteObjectVersion is used by tests to prove Object Lock refuses it.
func (c *Config) DeleteObjectVersion(ctx context.Context, bucket, key, version string) error {
	_, _, err := c.do(ctx, "s3", "DELETE", c.objectURL(bucket, key)+"?versionId="+url.QueryEscape(version), nil, nil)
	return err
}

type Object struct {
	Key  string
	Size int64
}

func (c *Config) ListObjects(ctx context.Context, bucket, prefix string) ([]Object, error) {
	var out []Object
	token := ""
	for {
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		b, _, err := c.do(ctx, "s3", "GET", c.host("s3")+"/"+bucket+"?"+q.Encode(), nil, nil)
		if err != nil {
			return nil, err
		}
		var r struct {
			Contents []struct {
				Key  string
				Size int64
			}
			IsTruncated           bool
			NextContinuationToken string
		}
		if err := xml.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		for _, o := range r.Contents {
			out = append(out, Object{o.Key, o.Size})
		}
		if !r.IsTruncated {
			return out, nil
		}
		token = r.NextContinuationToken
	}
}

// ---- Secrets Manager ----

func (c *Config) GetSecretValue(ctx context.Context, id string) (string, error) {
	req, _ := json.Marshal(map[string]string{"SecretId": id})
	b, err := c.jsonCall(ctx, "secretsmanager", "secretsmanager.GetSecretValue", req)
	if err != nil {
		return "", err
	}
	var r struct{ SecretString string }
	return r.SecretString, json.Unmarshal(b, &r)
}

// ---- KMS (asymmetric signing) ----

// KMSSign signs with an ECC_NIST_P384 key; the result is ASN.1 DER. messageType "DIGEST"
// passes a SHA-384 digest; "RAW" passes the message and KMS hashes it (AWS: up to 4096 bytes).
func (c *Config) KMSSign(ctx context.Context, keyID string, msg []byte, messageType string) ([]byte, error) {
	req, _ := json.Marshal(map[string]string{"KeyId": keyID, "Message": base64.StdEncoding.EncodeToString(msg),
		"MessageType": messageType, "SigningAlgorithm": "ECDSA_SHA_384"})
	b, err := c.jsonCall(ctx, "kms", "TrentService.Sign", req)
	if err != nil {
		return nil, err
	}
	var r struct{ Signature string }
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(r.Signature)
}

// KMSPublicKey returns the key's public half as SPKI DER.
func (c *Config) KMSPublicKey(ctx context.Context, keyID string) ([]byte, error) {
	req, _ := json.Marshal(map[string]string{"KeyId": keyID})
	b, err := c.jsonCall(ctx, "kms", "TrentService.GetPublicKey", req)
	if err != nil {
		return nil, err
	}
	var r struct{ PublicKey string }
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(strings.TrimSpace(r.PublicKey))
}
