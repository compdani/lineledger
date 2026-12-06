package auth

import (
	"database/sql"
	"errors"
	"fmt"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const EventAccountDeleted = "account_deleted"

var ErrDeleteAccountPassword = errors.New("the provided password is incorrect")

type DeleteAccountBlocked struct {
	Message string
}

func (e *DeleteAccountBlocked) Error() string { return e.Message }

// DeleteOwnStaffAccount removes the signed-in identity and revokes its grants.
// The user, password and owner constraints are checked in the write transaction.
func DeleteOwnStaffAccount(e *core.RequestEvent, userID, password string) error {
	return e.App.RunInTransaction(func(tx core.App) error {
		user, err := tx.FindRecordById(CollectionUsers, userID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !IsStaffEligible(user) {
			return ErrIneligibleAccount
		}
		if err != nil {
			return err
		}
		if password == "" || !user.ValidatePassword(password) {
			return ErrDeleteAccountPassword
		}
		if err := checkStaffDeletion(tx, user); err != nil {
			return err
		}
		if err := removeStaffCredentials(tx, user.Id); err != nil {
			return err
		}
		// These are user-owned records in Laravel. PocketBase also clears all
		// optional user references and handles configured cascades on Delete.
		for _, target := range []struct{ collection, field string }{
			{CollectionCompanyInvitations, "invited_by"},
			{CollectionCompanyMembers, "user"},
			{CollectionLegalAcceptances, "user"},
			{CollectionStaffSessions, "user"},
			{"user_preferences", "user"},
			{"report_email_schedules", "user"},
			{"support_tickets", "user"},
			{"ll_stripe_oauth_states", "user"},
		} {
			records, err := tx.FindRecordsByFilter(target.collection, target.field+" = {:user}", "", 0, 0,
				dbx.Params{"user": user.Id})
			if err != nil {
				return err
			}
			for _, record := range records {
				if err := tx.Delete(record); err != nil {
					return err
				}
			}
		}
		if err := tx.Delete(user); err != nil {
			return err
		}
		return saveSecurityEvent(tx, e, securityEventInput{
			Event: EventAccountDeleted, ActorCollection: CollectionUsers, ActorID: user.Id,
		})
	})
}

func checkStaffDeletion(tx core.App, user *core.Record) error {
	params := dbx.Params{"user": user.Id, "owner": string(RoleOwner)}
	var company string
	err := tx.DB().NewQuery(`
		SELECT c.name
		FROM company_members AS m JOIN companies AS c ON c.id = m.company
		WHERE m.user = {:user} AND m.role = {:owner} AND m.active = 1 AND m.revoked_at = '' AND c.deleted_at = ''
		  AND NOT EXISTS (
			SELECT 1 FROM company_members AS other JOIN users AS u ON u.id = other.user
			WHERE other.company = m.company AND other.user != m.user
			  AND other.role = {:owner} AND other.active = 1 AND other.revoked_at = ''
			  AND u.active = 1 AND u.verified = 1 AND u.disabled_at = ''
		  )
		ORDER BY c.name, c.id LIMIT 1
	`).Bind(params).Row(&company)
	if err == nil {
		return &DeleteAccountBlocked{fmt.Sprintf("You are the only active owner of %s. Transfer ownership before deleting your account.", company)}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	if user.GetBool("site_admin") {
		var other bool
		err := tx.DB().NewQuery(`
			SELECT EXISTS (
				SELECT 1 FROM users WHERE id != {:user} AND site_admin = 1
					AND active = 1 AND verified = 1 AND disabled_at = ''
			)
		`).Bind(params).Row(&other)
		if err != nil {
			return err
		}
		if !other {
			return &DeleteAccountBlocked{"You are the last active site administrator."}
		}
	}

	// Laravel's restore requester and completed reconciliation references
	// restrict deletion. Exports and optional business attribution survive.
	var restricted bool
	if err := tx.DB().NewQuery(`
		SELECT EXISTS (SELECT 1 FROM ll_backup_operations WHERE kind = 'restore' AND requester = {:user})
		    OR EXISTS (SELECT 1 FROM bank_reconciliations WHERE completed_by_user = {:user})
	`).Bind(params).Row(&restricted); err != nil {
		return err
	}
	if restricted {
		return &DeleteAccountBlocked{"Your account is referenced by a company restore or a completed bank reconciliation."}
	}
	return nil
}

func removeStaffCredentials(tx core.App, userID string) error {
	user := dbx.Params{"user": userID}
	// Company API keys belong to the company. Deleting the user clears only their attribution.
	for _, collection := range []string{"ll_oauth_access_tokens", "ll_oauth_refresh_tokens"} {
		if _, err := tx.DB().Update(collection, dbx.Params{"inactive": true}, dbx.NewExp("user_id = {:user} AND inactive = 0", user)).Execute(); err != nil {
			return err
		}
	}
	for _, collection := range []string{"ll_oauth_auth_codes", "ll_oauth_pkce", "ll_oauth_consents"} {
		if _, err := tx.DB().Delete(collection, dbx.NewExp("user_id = {:user}", user)).Execute(); err != nil {
			return err
		}
	}
	_, err := tx.DB().Delete(CollectionChallengeReservations,
		dbx.NewExp("collection_name = {:collection} AND record_id = {:user}", dbx.Params{"collection": CollectionUsers, "user": userID})).Execute()
	return err
}
