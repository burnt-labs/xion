package types

// Events emitted by the revocation messages.
const (
	// EventTypeRevokeDkimPubKey is emitted once per MsgRevokeDkimPubKey. It
	// carries one AttributeKeySelector per record the revocation removed.
	EventTypeRevokeDkimPubKey = "dkim_pubkey_revoked"
	// EventTypeUnrevokeDkimPubKey is emitted once per MsgUnrevokeDkimPubKey.
	EventTypeUnrevokeDkimPubKey = "dkim_pubkey_unrevoked"

	AttributeKeyDomain       = "domain"
	AttributeKeySelector     = "selector"
	AttributeKeyKeyHash      = "key_hash"
	AttributeKeyRemovedCount = "removed_count"
)
