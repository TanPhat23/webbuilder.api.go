# INTEGRATION_ENCRYPTION_KEY

Encrypts the third-party tokens users store with us (today: Figma personal access tokens in
`"UserIntegration"."SecretCipher"`). AES-256-GCM, with the owner's user id as associated data.
Code: `internal/figma/secretbox.go`.

## Format

- Env var `INTEGRATION_ENCRYPTION_KEY`: base64 of exactly 32 random bytes.
- Generate one: `openssl rand -base64 32`
- It lives only in the Railway production environment of the API service. It is not in git or
  the database. Do not print it in logs or paste it into chat or tickets.
- If it is unset or malformed, the Figma import reports `available: false` and the rest of the
  API runs normally.

## What losing it costs

Ciphertexts cannot be opened without the key. The stored tokens are unrecoverable, and users
have to paste their Figma token again. Nothing else depends on the key, and the user's
projects are untouched. So the key needs a backup, but losing it is an inconvenience, not an outage.

## Backup

Keep a copy in the team password manager (a secure note named `webbuilder INTEGRATION_ENCRYPTION_KEY
(production)`), separate from the Railway project, so a lost or deleted Railway environment does not
take the key with it. Update the note in the same change as any rotation.

## Rotation

There is no key versioning: a ciphertext carries no key id, and the service holds one key. Rotate
when the key may have been exposed, and at least when someone who had access to Railway variables
leaves.

1. Generate a new key: `openssl rand -base64 32`.
2. Update the password-manager note first.
3. Set the new value on the API service in Railway and let it redeploy (the variable is read at
   startup).
4. Delete the rows that the new key cannot open, so users see "not connected" rather than an
   error: `DELETE FROM "UserIntegration";` Users reconnect by pasting their token again.

Step 3 and step 4 should happen close together. Between them, an existing connection returns an
error on use instead of "not connected".

If re-entry is not acceptable, a re-encrypt migration is needed instead: read each row with the old
key, seal it with the new one using the same user id as associated data, and write it back in one
transaction. That needs both keys loaded at once, which the code does not support yet.
