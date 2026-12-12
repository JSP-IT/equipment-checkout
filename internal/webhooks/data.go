package webhooks

import (
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// The JSON representations of the register's records, shared by the events' data and the versioned API, so that
// a receiver can treat an event and an API answer alike. Loans name their borrower only by ID: the borrower's
// name and email address are not sent to other systems.

// CategoryRef names a category.
type CategoryRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Equipment is an item.
type Equipment struct {
	ID            string       `json:"id"`
	AssetTag      string       `json:"assetTag"`
	Name          string       `json:"name"`
	Category      *CategoryRef `json:"category"`
	Description   string       `json:"description"`
	SerialNumber  string       `json:"serialNumber"`
	Location      string       `json:"location"`
	Condition     string       `json:"condition"`
	Status        string       `json:"status"`
	Availability  string       `json:"availability"`
	ExternalRef   string       `json:"externalRef"`
	CurrentLoanID *string      `json:"currentLoanId"`
	DueDate       *string      `json:"dueDate"` // the open loan's due date
	// The care dates (version 0.3.0): the next inspection, the next calibration and the end of the warranty.
	InspectionDue  *string `json:"inspectionDue"`
	CalibrationDue *string `json:"calibrationDue"`
	WarrantyEnds   *string `json:"warrantyEnds"`
	Version        int     `json:"version"`
	CreatedAt      string  `json:"createdAt"`
	UpdatedAt      string  `json:"updatedAt"`
}

// optDate returns a date as YYYY-MM-DD, or nil for none.
func optDate(d domain.Date) *string {
	if d.IsZero() {
		return nil
	}
	s := d.String()
	return &s
}

// EquipmentOf returns the representation of an item.
func EquipmentOf(e store.Equipment) Equipment {
	out := Equipment{ID: e.ID, AssetTag: e.AssetTag, Name: e.Name, Description: e.Description, SerialNumber: e.SerialNumber,
		Location: e.Location, Condition: string(e.Condition), Status: string(e.Status), Availability: string(e.Availability()),
		ExternalRef: e.ExternalRef, InspectionDue: optDate(e.InspectionDue), CalibrationDue: optDate(e.CalibrationDue),
		WarrantyEnds: optDate(e.WarrantyEnds), Version: e.Version, CreatedAt: utc(e.CreatedAt), UpdatedAt: utc(e.UpdatedAt)}
	if e.CategoryID != "" {
		out.Category = &CategoryRef{ID: e.CategoryID, Name: e.CategoryName}
	}
	if e.Loan != nil {
		id, due := e.Loan.ID, e.Loan.DueDate.String()
		out.CurrentLoanID, out.DueDate = &id, &due
	}
	return out
}

// EquipmentRef names the item of a loan.
type EquipmentRef struct {
	ID       string `json:"id"`
	AssetTag string `json:"assetTag"`
	Name     string `json:"name"`
}

// BorrowerRef names the borrower of a loan by ID only.
type BorrowerRef struct {
	ID string `json:"id"`
}

// Loan is a loan.
type Loan struct {
	ID              string       `json:"id"`
	Equipment       EquipmentRef `json:"equipment"`
	Borrower        BorrowerRef  `json:"borrower"`
	CheckedOutAt    string       `json:"checkedOutAt"`
	DueDate         string       `json:"dueDate"`
	ReturnedAt      *string      `json:"returnedAt"`
	State           string       `json:"state"`
	DaysOverdue     int          `json:"daysOverdue"`
	ReturnCondition *string      `json:"returnCondition"`
	ExternalRef     string       `json:"externalRef"`
}

// LoanOf returns the representation of a loan on today.
func LoanOf(l store.Loan, today domain.Date) Loan {
	out := Loan{ID: l.ID, Equipment: EquipmentRef{ID: l.EquipmentID, AssetTag: l.AssetTag, Name: l.EquipmentName},
		Borrower: BorrowerRef{ID: l.BorrowerID}, CheckedOutAt: utc(l.CheckedOutAt), DueDate: l.DueDate.String(),
		State: string(l.State(today)), DaysOverdue: l.DaysOverdue(today), ExternalRef: l.ExternalRef}
	if l.Returned() {
		t := utc(l.ReturnedAt)
		out.ReturnedAt = &t
	}
	if l.ReturnCondition != "" {
		c := string(l.ReturnCondition)
		out.ReturnCondition = &c
	}
	return out
}

// DeletedEquipment is the data of an equipment.deleted event: the deleted item's ID and asset tag.
type DeletedEquipment struct {
	ID       string `json:"id"`
	AssetTag string `json:"assetTag"`
}

func utc(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
