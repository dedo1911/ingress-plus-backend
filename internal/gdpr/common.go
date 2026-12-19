// Package gdpr implements the self-service data export and account deletion
// behind /api/gdpr/*. See docs/gdpr.md for the deletion matrix and the manual
// PocketBase steps this code relies on.
package gdpr

import (
	"database/sql"
	"errors"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const usersCollection = "users"

// optionalCollections are the only collections allowed to be absent: the bug
// tracker is unused and likely to be removed, and the NL-1331 tables belong to
// a feature that is not live yet. Every other collection holding user data is
// part of the product, so a missing one is a deployment error that must fail
// the request, not be skipped as "nothing to delete".
var optionalCollections = map[string]bool{
	"bug_reports":     true,
	"bug_comments":    true,
	"bug_upvotes":     true,
	"user_nl_visits":  true,
	"user_nl_letters": true,
	"nl1331_portals":  true,
}

// findRecords returns every record of a collection matching expr (all of them
// when expr is nil), or nil when an optional collection does not exist.
//
// Collection schemas live in the PocketBase instance, not in git. Only
// "collection not found" on an optional collection is skipped: any other
// error aborts, because swallowing it would let a delete report success while
// leaving the user's rows behind.
func findRecords(app core.App, collection string, expr dbx.Expression) ([]*core.Record, error) {
	if _, err := app.FindCachedCollectionByNameOrId(collection); err != nil {
		if optionalCollections[collection] && errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return app.FindAllRecords(collection, expr)
}

// collectionExists reports whether an optional collection is present. Like
// findRecords it only treats "not found" as absence.
func collectionExists(app core.App, collection string) (bool, error) {
	if _, err := app.FindCachedCollectionByNameOrId(collection); err != nil {
		if optionalCollections[collection] && errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// owned is the common "column = this user" expression, bound as a parameter.
func owned(column, userID string) dbx.Expression {
	return dbx.HashExp{column: userID}
}
