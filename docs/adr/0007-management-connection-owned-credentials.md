# 0007. Management Connection owns its application credentials

- Status: Accepted
- Date: 2026-11-30
- Deciders: LoopForge platform
- Related: #1, #2, #6, ADR 0006

## Context

The first external Work Item implementation reused the notification Bot
records as the single encrypted store for Feishu application credentials. A
Management Connection referenced a Bot ID; the adapter opened the Bot secret
when it needed a `tenant_access_token`.

That reuse leaked chat concepts into Bitable configuration. To create the Bot
record an operator went through the chat-bot wizard: credentials, enterprise
confirmation from the first inbound chat message, then a notification
recipient and trial send. None of those steps matter for a Bitable connection.
The app only needs to read and write records, create fields, subscribe to
document events, and be an editor of the Base. Requiring a chat message before
the connection could be configured was pure friction, and it made a
management configuration depend on an unrelated subsystem.

## Decision

A Management Connection owns its own Feishu application credentials.

- `app_id` is stored with the connection payload; `app_secret` is a separate
  column sealed with the credential keyring (`credcrypt`) and bound to the
  connection ID through AAD. The secret is write-only: responses report only
  `secretConfigured`, and the value appears in neither the payload JSON nor an
  API response.
- Saving a connection accepts `appId` and `appSecret`. An empty secret keeps
  the stored ciphertext, so editing another field does not require retyping
  it. A new App ID always requires a secret; changing the App ID likewise.
- The adapter resolves `(appID, secret)` from the connection. Connections
  saved before this change keep their legacy Bot ID and fall back to the Bot
  credential until an administrator re-saves them with their own App ID and
  App Secret.
- The system configuration page asks for App ID and App Secret directly and
  no longer references 通道管理. Chat Bots remain a separate feature for
  notifications and conversations.
- An enabled connection whose App ID is not already served by an enabled
  notification Bot runs its own Feishu long connection with those credentials
  and installs the Bitable record and field handlers on it. When a Bot already
  holds a long connection for the same App ID, the Bot connection carries the
  handlers: Feishu delivers one application's events to one connection, so a
  second connection could split chat messages away from the Bot.
- No data migration runs in code. AutoMigrate adds the `app_secret` column; the
  fallback keeps old rows working.

## Consequences

- Bitable setup is: create a Feishu app, grant Bitable record read/write,
  field creation and document-event subscription over the long connection, add
  it as a Base collaborator with manage permission, then paste App ID and App
  Secret into the connection.
  No chat message, enterprise confirmation or notification recipient is
  involved, and real-time record changes still arrive because the connection
  runs the long connection itself.
- The connection's secret is protected the same way as Bot secrets and cannot
  be read back through the API. Losing the keyring means re-entering secrets,
  as with Bots.
- Connections can be rotated independently from chat Bots.
- Two credential paths exist during the compatibility window. The adapter
  prefers connection-owned credentials; the legacy path is read-only and
  disappears as connections are re-saved.
- Tests cover sealing and non-exposure at the repository layer, inline
  credentials over the HTTP surface, the legacy fallback, and the absence of a
  Bot selector in the UI.

## Alternatives considered

- **Keep the Bot reference and hide the wizard:** the connection would still
  depend on a record whose lifecycle and permissions belong to chat.
- **Store the secret in the connection payload JSON:** simpler, but the secret
  would be serialized with every connection read and impossible to exclude
  reliably from API responses.
- **Startup migration from Bot records to connection credentials:** violates
  the repository rule that code does not migrate or seed data, and silently
  copies a secret into a new location.
