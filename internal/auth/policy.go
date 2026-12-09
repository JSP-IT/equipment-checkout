package auth

import "github.com/JSP-IT/equipment-checkout/internal/store"

// The permission rules, in one place:
//
//   - Users (the standard role) see the equipment, its availability and the loans, check equipment out and in,
//     extend loans, and add and edit borrowers. They download the equipment list.
//   - Administrators also manage the equipment register and its categories, anonymise and delete borrowers, import
//     and export data with personal details (borrowers and loans), read the audit trail, and manage users,
//     settings, webhooks and API tokens.

// CanLend reports whether u may check equipment out and in and keep borrower records.
func CanLend(u store.User) bool {
	return u.Active && (u.Role == store.RoleAdmin || u.Role == store.RoleUser)
}

// CanManageEquipment reports whether u may add, change, retire and delete equipment and categories.
func CanManageEquipment(u store.User) bool { return IsAdmin(u) }

// CanRemoveBorrowers reports whether u may anonymise and delete borrowers.
func CanRemoveBorrowers(u store.User) bool { return IsAdmin(u) }

// CanExportPersonalData reports whether u may download lists that name borrowers.
func CanExportPersonalData(u store.User) bool { return IsAdmin(u) }

// CanImport reports whether u may import CSV files.
func CanImport(u store.User) bool { return IsAdmin(u) }

// CanManageUsers reports whether u may manage users, settings, webhooks and API tokens, and read the audit trail.
func CanManageUsers(u store.User) bool { return IsAdmin(u) }

// IsAdmin reports whether u is an active administrator.
func IsAdmin(u store.User) bool { return u.Active && u.Role == store.RoleAdmin }
