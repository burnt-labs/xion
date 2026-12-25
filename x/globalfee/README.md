# Global fee module

The Global fee module is based on [Gaia's implementation](https://github.com/cosmos/gaia). Which is supplied by the great folks at [TGrade](https://github.com/confio/tgrade) 👋, with minor modifications. All credits and big thanks go to the original authors.

More information about Cosmoshub fee system please check [here](https://github.com/cosmos/gaia/blob/v17.3.0/docs/docs/modules/globalfee.md).

## Parameters and governance

The module stores its parameters in its own keeper. Governance updates them with
`/xion.globalfee.v1.MsgUpdateParams`, using the governance module account as
`authority`. The message replaces all three fields in `params`:
`minimum_gas_prices`, `bypass_min_fee_msg_types`, and
`max_total_bypass_min_fee_msg_gas_usage`. Legacy param-change proposals are no
longer supported.

The v32 upgrade migrates the existing values from the legacy `params` store.
Missing legacy fields retain their defaults. Query the current values with
`xiond query globalfee params`.

## Zero-fee bypass transactions

A transaction whose messages are all in `bypass_min_fee_msg_types` may pay no
fee, up to `max_total_bypass_min_fee_msg_gas_usage` gas. When it pays nothing,
the ante handler first checks, without writing state, that each message can
succeed, and rejects the transaction with `insufficient fee` if one cannot:

- `/xion.v1.MsgSend` and `/xion.v1.MsgMultiSend`: the amount meets the
  platform minimum, the denoms are send-enabled, no recipient is blocked, and
  the sender can cover the amount when the message runs: its spendable balance,
  plus what earlier messages in the transaction paid it after the platform fee,
  less what it already sent.
- `/cosmos.authz.v1beta1.MsgRevoke`: an unexpired grant exists for the
  granter, grantee and message type.
- `/cosmos.feegrant.v1beta1.MsgRevokeAllowance`: an allowance exists.
- `/xion.jwk.v1.MsgDeleteAudience` and `/xion.jwk.v1.MsgDeleteAudienceClaim`:
  the audience or claim exists and the signer is its admin.

A message may not remove the same grant, allowance, audience or claim as an
earlier message in the transaction. Other bypass types are not checked, and
because they may move funds, sends after one skip the balance check. A
transaction that pays a fee, and simulation, skip the check.
