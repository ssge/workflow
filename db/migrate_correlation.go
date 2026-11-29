package db

import "gorm.io/gorm"

var correlationChecks = []widenedCheck{
	{"operations", "chk_operations_kind",
		"kind IN ('Deploy','Start','CompleteTask','EditVariables','RetryIncident')",
		"kind IN ('Deploy','Start','CompleteTask','EditVariables','RetryIncident','Correlate')"},
}

// correlationMigration (version 6) admits the Correlate command kind and
// keeps subscription identity immutable and terminal states final.
func correlationMigration(tx *gorm.DB) error {
	if err := widenChecks(tx, correlationChecks); err != nil {
		return err
	}
	if err := guard(tx, "subscription_identity_immutable", "message_subscriptions",
		"UPDATE OF activation_id, instance_id, element_id, message_name, correlation_key, created_at", ""); err != nil {
		return err
	}
	if err := guard(tx, "subscription_terminal", "message_subscriptions", "UPDATE", "OLD.state <> 'ACTIVE'"); err != nil {
		return err
	}
	return guard(tx, "subscriptions_no_delete", "message_subscriptions", "DELETE", "")
}
