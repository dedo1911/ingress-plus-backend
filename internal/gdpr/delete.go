package gdpr

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

var (
	// ErrConfirmMismatch: the typed confirmation is not the account's current
	// username (or email, for an account without one). Nothing was changed.
	ErrConfirmMismatch = errors.New("confirmation does not match the account")
	// ErrPluginsNotAcknowledged: the account authors IITC plugins and the
	// caller did not acknowledge that they are deleted with it.
	ErrPluginsNotAcknowledged = errors.New("deleting the account also deletes its IITC plugins; acknowledge this to continue")
)

// DeleteResult is what the caller is told was removed.
type DeleteResult struct {
	PluginsDeleted int
	// Nl1331VisitsDeleted counts rows of user_nl_visits, whose required,
	// non-cascading user relation would otherwise block deleting the account.
	Nl1331VisitsDeleted int
	// Nl1331LettersDeleted counts rows of user_nl_letters (same blocking
	// user relation as user_nl_visits).
	Nl1331LettersDeleted int
	PlayersDeleted       int
	MediasAnonymised     int
	UploadsDeleted       int
}

// ConfirmTarget is the text an agent must type to confirm deleting their
// account: the username, or the email for an account that has none. The
// website and the backend must agree on this, so it lives in one place.
func ConfirmTarget(user *core.Record) string {
	if u := user.GetString("username"); u != "" {
		return u
	}
	return user.Email()
}

// Delete removes the account and everything provably theirs in one
// transaction: on any error nothing is changed.
//
// Every read and write goes through txApp. Mixing in the outer app would use
// a different connection, so it would neither see this transaction's writes
// nor be rolled back with them (and could deadlock on SQLite's single writer).
//
// The confirmation is checked against the user re-read inside the
// transaction, not against the record the auth middleware loaded earlier, so a
// username changed between the two cannot confirm the wrong account.
//
// Mediagress rows are matched only through players.user, never through
// uploader_ign: the upload route is unauthenticated and the nickname is
// self-asserted, so a nickname match would let anyone delete (or let us
// delete) another agent's history. Rows the account cannot be proven to own
// stay untouched and are handled by an admin on request (docs/gdpr.md).
func Delete(app core.App, userID, confirm string, deletePlugins bool) (DeleteResult, error) {
	var res DeleteResult
	var committed bool

	err := app.RunInTransaction(func(txApp core.App) error {
		// Registered first so it runs before PocketBase's own post-commit work
		// and records whether the transaction really committed.
		txApp.TxInfo().OnComplete(func(txErr error) error {
			committed = txErr == nil
			return nil
		})

		user, err := txApp.FindRecordById(usersCollection, userID)
		if err != nil {
			return err
		}

		target := ConfirmTarget(user)
		if confirm == "" || target == "" || confirm != target {
			return ErrConfirmMismatch
		}

		plugins, err := findRecords(txApp, "iitc_plugins", owned("author", userID))
		if err != nil {
			return err
		}
		if len(plugins) > 0 && !deletePlugins {
			return ErrPluginsNotAcknowledged
		}

		if err := deleteMediagress(txApp, userID, &res); err != nil {
			return err
		}

		// Bug reports go first, taking everyone's comments and upvotes on
		// them along: those would otherwise be orphaned (or block the delete
		// if the relation is required). Then the user's own, on other reports.
		// The subquery needs bug_reports itself; with the bug tracker only
		// partly present (reports gone, comments left) it would fail the whole
		// delete, so it is skipped when the reports collection is missing.
		hasReports, err := collectionExists(txApp, "bug_reports")
		if err != nil {
			return err
		}
		if hasReports {
			onMyReports := dbx.NewExp("bug IN (SELECT id FROM bug_reports WHERE reporter = {:uid})", dbx.Params{"uid": userID})
			for _, collection := range []string{"bug_comments", "bug_upvotes"} {
				if _, err := deleteRecords(txApp, collection, onMyReports); err != nil {
					return err
				}
			}
		}
		for _, step := range []struct{ collection, column string }{
			{"bug_comments", "user"},
			{"bug_upvotes", "user"},
			{"bug_reports", "reporter"},
			{"user_badges", "user"},
			{"iitc_tokens", "user"},
			{"user_nl_visits", "user"},
			{"user_nl_letters", "user"},
		} {
			n, err := deleteRecords(txApp, step.collection, owned(step.column, userID))
			if err != nil {
				return err
			}
			switch step.collection {
			case "user_nl_visits":
				res.Nl1331VisitsDeleted = n
			case "user_nl_letters":
				res.Nl1331LettersDeleted = n
			}
		}

		// Record by record, not raw SQL, so version files are removed and the
		// cascade onto iitc_plugin_versions runs.
		for _, p := range plugins {
			if err := txApp.Delete(p); err != nil {
				return fmt.Errorf("deleting plugin %s: %w", p.Id, err)
			}
		}
		res.PluginsDeleted = len(plugins)

		// PocketBase removes the _externalAuths / _authOrigins rows with it.
		return txApp.Delete(user)
	})
	// PocketBase runs file removal (plugin icons, version files, bug
	// attachments) after the commit and joins its errors into the result. The
	// rows are already gone by then, so reporting failure would tell the agent
	// their deletion did not happen when it did. Only a rollback is an error;
	// a leftover file is logged by id for an admin to sweep.
	if err != nil && committed {
		app.Logger().Error("gdpr delete: post-commit cleanup failed", "user", userID, "error", err)
		return res, nil
	}
	if err != nil {
		return DeleteResult{}, err
	}
	return res, nil
}

// deleteRecords deletes the matching records and returns how many it removed
// itself (one a cascade already took is not counted).
func deleteRecords(txApp core.App, collection string, expr dbx.Expression) (int, error) {
	records, err := findRecords(txApp, collection, expr)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, r := range records {
		// An earlier step may have removed it already (cascade).
		if _, err := txApp.FindRecordById(collection, r.Id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return 0, err
		}
		if err := txApp.Delete(r); err != nil {
			return 0, fmt.Errorf("deleting %s %s: %w", collection, r.Id, err)
		}
		deleted++
	}
	return deleted, nil
}

// deleteMediagress anonymises the discoveries and deletes the upload log of
// every players record linked to the user, then the players records.
//
//   - medias is first-discovery only and is public catalogue content, so the
//     row stays but loses its attribution, using the same scrub markers a
//     moderator uses by hand (UNKNOWN / MACHINA; players.ClaimHistory refuses
//     UNKNOWN). The per-media inInventory block (acquisition time) is dropped
//     from original_data; the raw player id was stripped long ago.
//   - media_uploads rows are deleted rather than renamed to UNKNOWN: they are
//     uniquely indexed on (media_url_id, uploader_ign), so scrubbing two
//     agents' rows of the same media would collide.
//
// Raw SQL for the update, as elsewhere in this codebase, because a record save
// would stamp "updated", which moderators use to find rows awaiting curation.
// The player link is cleared before the players rows go, so a cascade-delete
// relation on medias.player can never take the Media itself with it.
func deleteMediagress(txApp core.App, userID string, res *DeleteResult) error {
	players, err := findRecords(txApp, "players", owned("user", userID))
	if err != nil {
		return err
	}
	// Guards the IN () list below, which is a syntax error when empty.
	if len(players) == 0 {
		return nil
	}

	params := dbx.Params{}
	holders := make([]string, len(players))
	for i, p := range players {
		key := fmt.Sprintf("p%d", i)
		holders[i] = "{:" + key + "}"
		params[key] = p.Id
	}
	in := strings.Join(holders, ",")

	{
		// json_valid: original_data may be NULL or '' on old rows, and
		// json_remove raises on malformed JSON, which would abort the whole
		// delete over one bad row.
		r, err := txApp.DB().NewQuery(`UPDATE medias SET
			uploader_ign = 'UNKNOWN',
			uploader_faction = 'MACHINA',
			player = '',
			original_data = CASE WHEN original_data IS NOT NULL AND json_valid(original_data)
				THEN json_remove(original_data, '$.inInventory') ELSE original_data END
			WHERE player IN (` + in + `)`).Bind(params).Execute()
		if err != nil {
			return fmt.Errorf("anonymising medias: %w", err)
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		res.MediasAnonymised = int(n)
	}

	{
		r, err := txApp.DB().NewQuery("DELETE FROM media_uploads WHERE player IN (" + in + ")").Bind(params).Execute()
		if err != nil {
			return fmt.Errorf("deleting media_uploads: %w", err)
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		res.UploadsDeleted = int(n)
	}

	for _, p := range players {
		if err := txApp.Delete(p); err != nil {
			return fmt.Errorf("deleting player %s: %w", p.Id, err)
		}
	}
	res.PlayersDeleted = len(players)
	return nil
}
