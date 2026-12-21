# Connect customer accounts with Go

Use the [Developer Platform](https://cloudprint.me/docs/developer-platform/) to let a customer authorize access to an existing account. For customers who sign up through your service, use [Managed Accounts](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/platform.md#managed-accounts).

## Developer Platform

Register an exact callback URL and RSA public key in the [Developer Portal](https://developer.cloudprint.me). Use an RSA key of at least 2048 bits and the portal's key UUID as `keyID`. For a local key, pass the unencrypted PKCS#1 or PKCS#8 private PEM to `NewApplication` on your server.

### Sign with a KMS or HSM

Pass a concurrency-safe `crypto.Signer` to keep the private key in your provider. Its `Public` method must return an `*rsa.PublicKey`. Its `Sign` method receives a SHA-256 digest and must return an RSA PKCS#1 v1.5 signature. Configure the provider to sign a digest directly, with no second hash.

```go
package integration

import (
	"crypto"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func WithSigner(clientID, keyID string, signer crypto.Signer) (*cp.Application, error) {
	return cp.NewApplicationWithSigner(clientID, keyID, signer, cp.Options{})
}
```

The SDK constructs the RS256 assertion, selects the audience, assigns a fresh `jti` and verifies the signature before sending. Assertions expire after 120 seconds. Set a provider timeout well below that. Go's synchronous `Sign` has no context parameter. Cancellation is checked before and after signing. Signing failures return `ErrSigning` without the provider's error text.

### Connect an existing account

Generate state with `crypto/rand.Text()`. Store it once alongside the signed-in customer and the pending operation. Send the browser to the consent URL. Register HTTPS callbacks, or HTTP on `localhost`, `127.0.0.1` or `[::1]` for local consent tests.

```go
package integration

import (
	"context"
	"errors"
	"net/url"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func Application(clientID, keyID string, pem []byte) (*cp.Application, error) {
	return cp.NewApplication(clientID, keyID, pem, cp.Options{})
}

func Consent(app *cp.Application, registeredURI, savedState string) (string, error) {
	return app.AuthorizationURL(registeredURI, savedState, []cp.Permission{cp.PrintersRead})
}

func CompleteConsent(ctx context.Context, app *cp.Application, rawQuery, savedState string) (*cp.AccountContext, error) {
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, errors.New("invalid consent callback")
	}
	id, err := cp.InstallationCallback(query, savedState)
	if err != nil || id == "" {
		return nil, err // nil, nil means the customer declined
	}
	client, err := app.Installation(cp.Installation{ID: id, Permissions: []cp.Permission{cp.PrintersRead}})
	if err != nil {
		return nil, err
	}
	return client.Me(ctx)
}
```

Consume the session's saved state once on return. The helper compares it in constant time and accepts `installed` and `permissions_updated`. Confirm the returned account is the intended customer before storing the installation and account IDs. On subsequent requests resolve both IDs from your authenticated tenant mapping. Never use a browser-supplied ID alone to authorize printing.

## Managed Accounts

Choose a stable external customer ID per application. Generate a new state for each invitation, including the first one. Use the exact registered HTTPS return URI without `result`, `state` or `agent_id` parameters. Store the full pending payload and **separately store the key**, which is sent as a header and omitted from request JSON. Managed creation requires a key of 1–200 visible ASCII characters without spaces.

```go
package integration

import (
	"context"
	"errors"
	"net/url"

	cp "github.com/cloudprint-me/cloudprint-go"
)

func Provision(ctx context.Context, app *cp.Application, id, name, uri, state, key string) (*cp.ManagedAccount, error) {
	return app.ManagedAccounts().Create(ctx, cp.CreateAccountRequest{
		ExternalCustomerID: id, Name: name, IdempotencyKey: key,
		Permissions: []cp.Permission{cp.PrintersRead, cp.DocumentsWrite, cp.PrintJobsWrite, cp.PrintJobsRead},
		Onboarding:  cp.Onboarding{ReturnURI: uri, State: state},
	})
}

func Invite(ctx context.Context, app *cp.Application, rel, uri, state, key, replaceID string) (*cp.IssuedInvitation, error) {
	return app.ManagedAccounts().Invitations(rel).Create(ctx, cp.CreateInvitationRequest{
		Name: "Front desk", IdempotencyKey: key, ReplacesEnrollmentID: replaceID,
		Onboarding: cp.Onboarding{ReturnURI: uri, State: state},
	})
}

func Connected(ctx context.Context, app *cp.Application, rel, enrollmentID, savedState string, q url.Values) (*cp.Client, error) {
	agentID, err := cp.OnboardingCallback(q, savedState)
	if err != nil || agentID == "" {
		return nil, err // nil, nil means the invitation expired
	}
	accounts := app.ManagedAccounts()
	invitation, err := accounts.Invitations(rel).Get(ctx, enrollmentID)
	if err != nil {
		return nil, err
	}
	if invitation.Status != cp.InvitationClaimed || invitation.AgentID == nil || *invitation.AgentID != agentID {
		return nil, errors.New("invitation has not been claimed by this computer")
	}
	account, err := accounts.Get(ctx, rel)
	if err != nil {
		return nil, err
	}
	if account.Status != cp.AccountActive || account.InstallationID == nil {
		return nil, errors.New("account has no active print connection")
	}
	return app.Installation(cp.Installation{
		ID: *account.InstallationID, AccountID: account.CloudPrintAccountID,
		Permissions: []cp.Permission{cp.PrintersRead, cp.DocumentsWrite, cp.PrintJobsWrite, cp.PrintJobsRead},
	})
}
```

1. Provisioning already includes the first invitation. Save `RelationshipID` for management, `CloudPrintAccountID` and `InstallationID` for printing, and `EnrollmentID` for this attempt. Check nullable fields before dereferencing them.
2. Open `account.OnboardingURL.Value()` when present. Keep the complete URL including its secret fragment. Never log or cache it. If relayed through your UI, use `Cache-Control: private, no-store`. For another computer call `Invite` with fresh state and a fresh key. Pass an empty replacement ID to add a computer, or a pending enrollment ID to replace its invitation. Save `issued.ID` and open `issued.OnboardingURL.Value()`.
3. On return, consume the stored state, parse `r.URL.RawQuery` with `url.ParseQuery` and reject parse errors. Resolve the saved relationship and enrollment from the same attempt. Check the invitation and account on the server. An agent can be connected with zero printers. Before printing, refresh the account and check `account.ReadyToPrint()`. List the computers with `app.ManagedAccounts().ListAgents(ctx, rel, cp.ListOptions{})` and the printers with `client.ListPrinters(ctx, cp.ListOptions{})`. Choose an online printer connected to an online computer.
4. After a lost response, repeat the identical creation request and original key. Each call signs a fresh RS256 assertion. To recover a relationship by customer ID, use `accounts.List(ctx, cp.AccountListOptions{ExternalCustomerID: id})` without a cursor.

Use the resulting client to [list printers and submit jobs](https://github.com/cloudprint-me/cloudprint-go/blob/main/docs/printing.md).
