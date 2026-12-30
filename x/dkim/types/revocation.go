package types

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"

	errorsmod "cosmossdk.io/errors"
)

const (
	// MaxRevokePrivKeyBytes caps the PEM-encoded private key carried by
	// MsgRevokeDkimPubKey. A 4096-bit RSA key in PKCS#1 or PKCS#8 PEM is about
	// 3.3 KiB, so 8 KiB leaves room for either encoding.
	MaxRevokePrivKeyBytes = 8 * 1024

	// MaxRSAKeyBits is the largest RSA modulus MsgRevokeDkimPubKey accepts.
	MaxRSAKeyBits = 4096
)

// ParseRevocationPrivateKey decodes the PEM-encoded RSA private key carried by
// MsgRevokeDkimPubKey. It rejects input over MaxRevokePrivKeyBytes before PEM
// decoding and keys whose modulus is over MaxRSAKeyBits. Both ValidateBasic
// and the message handler use it, so they accept exactly the same keys.
func ParseRevocationPrivateKey(privKey []byte) (*rsa.PrivateKey, error) {
	if len(privKey) > MaxRevokePrivKeyBytes {
		return nil, errorsmod.Wrapf(ErrParsingPrivKey, "private key is %d bytes, max %d", len(privKey), MaxRevokePrivKeyBytes)
	}
	block, _ := pem.Decode(privKey)
	if block == nil {
		return nil, errorsmod.Wrap(ErrParsingPrivKey, "failed to decode pem private key")
	}

	var rsaKey *rsa.PrivateKey
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		rsaKey = key
	} else {
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, errorsmod.Wrap(ErrParsingPrivKey, "failed to parse private key")
		}
		var ok bool
		rsaKey, ok = key.(*rsa.PrivateKey)
		if !ok {
			return nil, errorsmod.Wrap(ErrParsingPrivKey, "key is not an RSA private key")
		}
	}

	if bits := rsaKey.N.BitLen(); bits > MaxRSAKeyBits {
		return nil, errorsmod.Wrapf(ErrParsingPrivKey, "RSA key size %d bits exceeds max %d bits", bits, MaxRSAKeyBits)
	}
	return rsaKey, nil
}

// ParseUnrevokePubKey decodes the base64 RSA public key carried by
// MsgUnrevokeDkimPubKey, in the format MsgAddDkimPubKeys accepts, and returns
// its canonical revocation registry key (CanonicalizeRSAPublicKey). The
// decoded key is bounded by ValidateBasicMaxPubKeySizeBytes.
func ParseUnrevokePubKey(pubKey string) (string, error) {
	pubKeyBytes, err := DecodePubKeyWithLimit(pubKey, ValidateBasicMaxPubKeySizeBytes)
	if err != nil {
		return "", err
	}
	rsaPubKey, err := ParseRSAPublicKey(pubKeyBytes)
	if err != nil {
		return "", err
	}
	return CanonicalizeRSAPublicKey(rsaPubKey)
}
