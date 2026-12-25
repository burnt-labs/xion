package keeper

import (
	"bytes"
	"context"
	"math/big"

	"github.com/vocdoni/circom2gnark/parser"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"cosmossdk.io/collections"
	"cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"

	"github.com/burnt-labs/xion/internal/gaspanic"
	"github.com/burnt-labs/xion/x/dkim/types"
)

var _ types.QueryServer = Querier{}

type Querier struct {
	Keeper
}

func NewQuerier(keeper Keeper) Querier {
	return Querier{Keeper: keeper}
}

// DkimPubKey implements types.QueryServer.
func (k Querier) DkimPubKey(ctx context.Context, msg *types.QueryDkimPubKeyRequest) (*types.QueryDkimPubKeyResponse, error) {
	key := collections.Join(msg.Domain, msg.Selector)
	dkimPubKey, err := k.Keeper.DkimPubKeys.Get(ctx, key)
	if err != nil {
		return nil, err
	}

	return &types.QueryDkimPubKeyResponse{DkimPubKey: &types.DkimPubKey{
		Domain:       dkimPubKey.Domain,
		PubKey:       dkimPubKey.PubKey,
		Selector:     dkimPubKey.Selector,
		PoseidonHash: dkimPubKey.PoseidonHash,
		Version:      dkimPubKey.Version,
		KeyType:      dkimPubKey.KeyType,
	}}, nil
}

// DkimPubKeys implements types.QueryServer
func (k Querier) DkimPubKeys(ctx context.Context, msg *types.QueryDkimPubKeysRequest) (*types.QueryDkimPubKeysResponse, error) {
	// Direct lookup when both domain and selector are provided
	if msg.Domain != "" && msg.Selector != "" {
		key := collections.Join(msg.Domain, msg.Selector)
		dkimPubKey, err := k.Keeper.DkimPubKeys.Get(ctx, key)
		if err != nil {
			return nil, err
		}

		return &types.QueryDkimPubKeysResponse{
			DkimPubKeys: []*types.DkimPubKey{{
				Domain:       dkimPubKey.Domain,
				PubKey:       dkimPubKey.PubKey,
				Selector:     dkimPubKey.Selector,
				PoseidonHash: dkimPubKey.PoseidonHash,
				Version:      dkimPubKey.Version,
				KeyType:      dkimPubKey.KeyType,
			}},
			Pagination: nil,
		}, nil
	}

	// Parse pagination parameters
	limit := uint64(100)
	offset := uint64(0)
	useKeyBasedPagination := false
	countTotal := false
	var paginationKey []byte

	if msg.Pagination != nil {
		if msg.Pagination.Limit != 0 && msg.Pagination.Limit < limit {
			limit = msg.Pagination.Limit
		}
		if len(msg.Pagination.Key) > 0 {
			useKeyBasedPagination = true
			paginationKey = msg.Pagination.Key
		} else if msg.Pagination.Offset != 0 {
			offset = msg.Pagination.Offset
		}
		countTotal = msg.Pagination.CountTotal
	}

	// Set up the iterator range
	var ranger collections.Ranger[collections.Pair[string, string]]
	if msg.Domain != "" {
		ranger = collections.NewPrefixedPairRange[string, string](msg.Domain)
	}

	iter, err := k.Keeper.DkimPubKeys.Iterate(ctx, ranger)
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	keyCodec := k.Keeper.DkimPubKeys.KeyCodec()

	// For key-based pagination, fast-forward to the starting key
	if useKeyBasedPagination && len(paginationKey) > 0 {
		for ; iter.Valid(); iter.Next() {
			fullKey, err := iter.Key()
			if err != nil {
				return nil, err
			}
			buf := make([]byte, keyCodec.SizeNonTerminal(fullKey))
			n, err := keyCodec.EncodeNonTerminal(buf, fullKey)
			if err != nil {
				return nil, err
			}
			// Start from the first key >= pagination key
			if bytes.Compare(buf[:n], paginationKey) >= 0 {
				break
			}
		}
	}

	// Collect results
	var results []*types.DkimPubKey
	var lastKey collections.Pair[string, string]
	var hasLastKey bool
	skipped := uint64(0)
	collected := uint64(0)
	totalMatching := uint64(0)

	for ; iter.Valid(); iter.Next() {
		dkimPubKey, err := iter.Value()
		if err != nil {
			return nil, err
		}

		// Apply PoseidonHash filter if specified
		if len(msg.PoseidonHash) > 0 && !bytes.Equal(dkimPubKey.PoseidonHash, msg.PoseidonHash) {
			continue
		}

		totalMatching++

		// For offset-based pagination (without key), skip first 'offset' matching records
		if !useKeyBasedPagination && skipped < offset {
			skipped++
			continue
		}

		// Check if we've collected enough
		if collected >= limit {
			// We have one more record, so there's a next page
			if !hasLastKey {
				lastKey, _ = iter.Key()
				hasLastKey = true
			}
			// Continue iterating to count total if needed (for offset-based pagination or CountTotal)
			if !countTotal && useKeyBasedPagination {
				break
			}
			continue
		}

		pubKey := types.DkimPubKey{
			Domain:       dkimPubKey.Domain,
			PubKey:       dkimPubKey.PubKey,
			Selector:     dkimPubKey.Selector,
			PoseidonHash: dkimPubKey.PoseidonHash,
			Version:      dkimPubKey.Version,
			KeyType:      dkimPubKey.KeyType,
		}
		results = append(results, &pubKey)
		collected++
	}

	// Generate NextKey if there are more results
	var nextKey []byte
	if hasLastKey {
		buf := make([]byte, keyCodec.SizeNonTerminal(lastKey))
		n, err := keyCodec.EncodeNonTerminal(buf, lastKey)
		if err != nil {
			return nil, err
		}
		nextKey = buf[:n]
	}

	pageRes := &query.PageResponse{
		NextKey: nextKey,
		Total:   totalMatching,
	}

	return &types.QueryDkimPubKeysResponse{
		DkimPubKeys: results,
		Pagination:  pageRes,
	}, nil
}

func (k Querier) Authenticate(c context.Context, req *types.QueryAuthenticateRequest) (*types.AuthenticateResponse, error) {
	var verified bool

	// Fetch params at start to get public input indices
	params, err := k.Keeper.Params.Get(c)
	if err != nil {
		return nil, err
	}
	indices := params.PublicInputIndices

	// Only verify against a key the module authority controls.
	if err := k.ValidateVKeyAuthority(c, params.VkeyIdentifier); err != nil {
		return nil, err
	}

	// No gas is charged for this Stargate-whitelisted query — proof size and input limits
	// serve as the DoS governors, consistent with v28 behavior.
	// Reject oversized proof blobs before any deserialization to prevent allocator DoS.
	// A valid Circom Groth16/BN254 proof is ~350–500 bytes of JSON; anything beyond
	// MaxDKIMProofSizeBytes is not a legitimate proof.
	if uint64(len(req.Proof)) > types.MaxDKIMProofSizeBytes {
		return nil, errors.Wrapf(
			types.ErrProofTooLarge,
			"proof size %d bytes exceeds maximum allowed %d bytes",
			len(req.Proof),
			types.MaxDKIMProofSizeBytes,
		)
	}

	if uint64(len(req.PublicInputs)) < indices.MinLength {
		return nil, errors.Wrapf(types.ErrNotEnoughPublicInputs, "insufficient public inputs, need at least %d elements, got %d", indices.MinLength, len(req.PublicInputs))
	}

	if req.EmailHash != req.PublicInputs[indices.EmailHashIndex] {
		return nil, errors.Wrapf(types.ErrEmailHashMismatch, "email hash does not match public input, got %s, expected %s", req.EmailHash, req.PublicInputs[indices.EmailHashIndex])
	}

	// Verify tx_bytes match public inputs
	txPartsFromPublicInputs, err := types.ConvertStringArrayToBigInt(req.PublicInputs[indices.TxBytesRange.Start:indices.TxBytesRange.End])
	if err != nil {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot convert tx to bigint"), "failed to convert tx bytes public inputs to big int: %s", err.Error())
	}
	txBytesFromPublicInputs, err := types.ConvertBigIntArrayToString(txPartsFromPublicInputs)
	if err != nil {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot convert tx parts to big int"), "failed to convert tx bytes public inputs to string: %s", err.Error())
	}
	if !bytes.Equal(req.TxBytes, []byte(txBytesFromPublicInputs)) {
		return nil, errors.Wrapf(types.ErrTxBytesMismatch, "tx bytes do not match public inputs [%d:%d]", indices.TxBytesRange.Start, indices.TxBytesRange.End)
	}

	dkimDomainPInputBz, err := types.ConvertStringArrayToBigInt(req.PublicInputs[indices.DkimDomainRange.Start:indices.DkimDomainRange.End])
	if err != nil {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot convert domain to big int"), "failed to convert dkim domain public inputs: %s", err.Error())
	}
	dkimDomainPInput, err := types.ConvertBigIntArrayToString(dkimDomainPInputBz)
	if err != nil {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot convert domain bigint to string"), "failed to convert dkim domain public inputs to string: %s", err.Error())
	}

	dkimHashPInput := req.PublicInputs[indices.DkimHashIndex]
	dkimHashPInputBig, ok := new(big.Int).SetString(dkimHashPInput, 10)
	if !ok {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot parse dkim hash"), "failed to parse dkim hash public input")
	}

	res, err := k.DkimPubKeys(c, &types.QueryDkimPubKeysRequest{
		Domain:       dkimDomainPInput,
		PoseidonHash: dkimHashPInputBig.Bytes(),
		Pagination:   nil,
	})
	if err != nil {
		return nil, err
	}
	if len(res.DkimPubKeys) == 0 {
		return nil, errors.Wrapf(types.ErrNoDkimPubKey, "no dkim pubkey found for domain and poseidon hash")
	}

	emailHostFromPublicInputs, err := types.ConvertStringArrayToBigInt(req.PublicInputs[indices.EmailHostRange.Start:indices.EmailHostRange.End])
	if err != nil {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot convert email host to bigint"), "failed to convert allowed email hosts to big int: %s", err.Error())
	}

	emailHostFromPublicInputsString, err := types.ConvertBigIntArrayToString(emailHostFromPublicInputs)
	if err != nil {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot convert email host bigint to string"), "failed to convert allowed email hosts to string: %s", err.Error())
	}

	// Reject empty email host from public inputs
	if emailHostFromPublicInputsString == "" {
		return nil, errors.Wrapf(types.ErrEmailHostMismatch, "email host from public inputs is empty")
	}

	// If public inputs have email hosts but allowedEmailHosts is empty, return error
	if len(req.AllowedEmailHosts) == 0 {
		return nil, errors.Wrapf(types.ErrEmailHostMismatch, "email host from public inputs %s does not match any of the allowed email hosts", emailHostFromPublicInputsString)
	}

	// Check if the email host from public inputs is present in the allowedEmailHosts list
	if !IsSubset([]string{emailHostFromPublicInputsString}, req.AllowedEmailHosts) {
		return nil, errors.Wrapf(types.ErrEmailHostMismatch, "email host from public inputs %s does not match any of the allowed email hosts: %s", emailHostFromPublicInputsString, req.AllowedEmailHosts)
	}

	emailSubjectFromPublicInputs, err := types.ConvertStringArrayToBigInt(req.PublicInputs[indices.EmailSubjectRange.Start:indices.EmailSubjectRange.End])
	if err != nil {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot convert subject to big int"), "failed to convert email subject to big int: %s", err.Error())
	}

	emailSubjectFromPublicInputsString, err := types.ConvertBigIntArrayToString(emailSubjectFromPublicInputs)
	if err != nil {
		return nil, errors.Wrapf(errors.Wrap(types.ErrInvalidPublicInput, "cannot convert subject bigint to string"), "failed to convert email subject to string: %s", err.Error())
	}

	// Validate email subject for security and format compliance
	if !types.ValidateForcedSubject(emailSubjectFromPublicInputsString) {
		return nil, errors.Wrapf(types.ErrInvalidEmailSubject, "email subject validation failed: %s", emailSubjectFromPublicInputsString)
	}

	// Wrap circom2gnark/gnark calls with panic recovery — same risk as the ZK
	// ProofVerify path: malformed proofs can trigger panics in the gnark library.
	sdkCtx := sdk.UnwrapSDKContext(c)
	func() {
		defer func() {
			if r := recover(); r != nil {
				gaspanic.Rethrow(r)
				sdkCtx.Logger().Error("panic during dkim proof verification", "panic", r)
				err = status.Error(codes.Internal, "internal error during dkim proof verification")
			}
		}()

		var snarkProof *parser.CircomProof
		snarkProof, err = parser.UnmarshalCircomProofJSON(req.Proof)
		if err != nil {
			return
		}

		var vkey *parser.CircomVerificationKey
		vkey, err = k.ZkKeeper.GetCircomVKeyByID(c, params.VkeyIdentifier)
		if err != nil {
			return
		}

		verified, err = k.ZkKeeper.Verify(c, snarkProof, vkey, &req.PublicInputs)
	}()
	if err != nil {
		return nil, err
	}

	return &types.AuthenticateResponse{Verified: verified}, nil
}

func (k Querier) Params(c context.Context, _ *types.QueryParamsRequest) (*types.QueryParamsResponse, error) {
	ctx := sdk.UnwrapSDKContext(c)

	p, err := k.GetParams(ctx)
	if err != nil {
		return nil, err
	}

	return &types.QueryParamsResponse{Params: &p}, nil
}

// IsSubset returns true if all elements in A are contained in B
func IsSubset[T comparable](a, b []T) bool {
	// Build a set from B for O(1) lookups
	set := make(map[T]struct{}, len(b))
	for _, v := range b {
		set[v] = struct{}{}
	}

	// Check if every element in A exists in B
	for _, v := range a {
		if _, exists := set[v]; !exists {
			return false
		}
	}
	return true
}
