package receipt

import (
	"errors"
	"strings"
)

// SignPayload signs another Cubicle statement (not a receipt) with the receipt keys, as a
// DSSE envelope of payloadType. Both keys are required: these statements are strict-only.
func SignPayload(payloadType string, body []byte, k Keys) (Envelope, error) {
	if !strings.HasPrefix(payloadType, "application/vnd.cubicle.") || payloadType == PayloadType {
		return Envelope{}, errors.New("SignPayload is for other Cubicle statement types")
	}
	if k.PQ == nil {
		return Envelope{}, errors.New("an ML-DSA-65 key is required")
	}
	return signEnvelope(payloadType, body, k)
}

// VerifyPayload checks an envelope from SignPayload against both pinned keys and returns
// the signed body. The caller parses it.
func VerifyPayload(env Envelope, payloadType string, pub PublicKeys) ([]byte, error) {
	if pub.EC == nil || pub.PQ == nil {
		return nil, errors.New("both an " + Alg + " and an " + AlgPQ + " public key are required")
	}
	body, okPQ, err := verifyEnvelope(env, payloadType, pub)
	if err == nil && !okPQ {
		err = errors.New("no valid ML-DSA-65 signature")
	}
	return body, err
}
