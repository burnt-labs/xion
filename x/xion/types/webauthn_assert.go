package types

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/url"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	errorsmod "cosmossdk.io/errors"

	sdktypes "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/internal/gaspanic"
)

// minAuthenticatorDataLength is the fixed authenticator data header: the
// 32-byte RP ID hash, the flags byte and the 4-byte signature counter.
const minAuthenticatorDataLength = 37

// verifyAuthentication is VerifyAuthentication; tests replace it to reach the
// panic handling.
var verifyAuthentication = VerifyAuthentication

// VerifyWebAuthnAssertion is the one WebAuthn assertion check used by the verify query and by
// native passkey verification: size limits, request validation, parsing, credential decode and
// VerifyAuthentication. It returns nil only on success; recovered non-gas panics become errors.
//
// rp is the relying party origin the credential was registered for, account
// the bech32 address of the account the credential belongs to, challenge the
// expected clientData challenge, credential the stored go-webauthn Credential
// JSON and assertion the CredentialAssertionResponse JSON the client signed.
func VerifyWebAuthnAssertion(ctx sdktypes.Context, rp, account, challenge string, credential, assertion []byte) (err error) {
	if len(assertion) > MaxWebAuthDataSize {
		return errorsmod.Wrapf(ErrWebAuthDataTooLarge,
			"data size %d exceeds maximum %d bytes", len(assertion), MaxWebAuthDataSize)
	}
	if len(credential) > MaxWebAuthDataSize {
		return errorsmod.Wrapf(ErrWebAuthDataTooLarge,
			"credential size %d exceeds maximum %d bytes", len(credential), MaxWebAuthDataSize)
	}

	// malformed WebAuthn data must not panic out of verification
	defer func() {
		if r := recover(); r != nil {
			gaspanic.Rethrow(r)
			err = errorsmod.Wrap(ErrNoValidWebAuth, fmt.Sprintf("panic during WebAuthn verification: %v", r))
		}
	}()

	rpURL, err := url.Parse(rp)
	if err != nil {
		return err
	}

	if err := ValidateCredentialRequest(bytes.NewReader(assertion)); err != nil {
		return errorsmod.Wrap(ErrNoValidWebAuth, err.Error())
	}

	data, err := protocol.ParseCredentialRequestResponseBody(bytes.NewReader(assertion))
	if err != nil {
		return errorsmod.Wrap(ErrNoValidWebAuth, err.Error())
	}

	var cred webauthn.Credential
	if err := json.Unmarshal(credential, &cred); err != nil {
		return err
	}

	verified, err := verifyAuthentication(ctx, rpURL, account, challenge, &cred, data)
	if err != nil {
		return err
	}
	if !verified {
		return errorsmod.Wrap(ErrNoValidWebAuth, "assertion was not verified")
	}
	return nil
}

// ValidateCredentialRequest checks that body decodes as a
// CredentialAssertionResponse whose authenticator data has a complete header.
func ValidateCredentialRequest(body io.Reader) error {
	var car protocol.CredentialAssertionResponse
	if err := json.NewDecoder(body).Decode(&car); err != nil {
		return err
	}

	return ValidateAuthenticatorData(car.AssertionResponse.AuthenticatorData)
}

// ValidateAuthenticatorData checks the fixed authenticator data header and
// that extension data is present when the header's ED flag says it is.
func ValidateAuthenticatorData(rawAuthData []byte) error {
	var a protocol.AuthenticatorData

	if minAuthenticatorDataLength > len(rawAuthData) {
		return fmt.Errorf("expected data greater than %d bytes. Got %d bytes", minAuthenticatorDataLength, len(rawAuthData))
	}

	a.RPIDHash = rawAuthData[:32]
	a.Flags = protocol.AuthenticatorFlags(rawAuthData[32])
	a.Counter = binary.BigEndian.Uint32(rawAuthData[33:37])

	// The ED flag says extension data follows the fixed-length header.
	if a.Flags.HasExtensions() && len(rawAuthData) == minAuthenticatorDataLength {
		return fmt.Errorf("extensions flag set but extension data is missing")
	}
	return nil
}
