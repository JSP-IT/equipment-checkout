package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

// Category groups equipment and can set its own loan period.
type Category struct {
	ID          string
	Name        string
	Description string
	LoanDays    int // 0: the default loan period
	Items       int // equipment in the category (not retired)
}

// ErrCategoryTaken is returned when another category has the name.
var ErrCategoryTaken = errors.New("a category with this name exists")

// Categories lists the categories by name, with their number of items.
func (s *Store) Categories(ctx context.Context) ([]Category, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.name, c.description, COALESCE(c.loan_days, 0),
		(SELECT COUNT(*) FROM equipment e WHERE e.category_id = c.id AND e.status != 'retired')
		FROM categories c ORDER BY c.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &c.LoanDays, &c.Items); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CategoryByID returns a category.
func (s *Store) CategoryByID(ctx context.Context, id string) (Category, error) {
	var c Category
	err := s.db.QueryRowContext(ctx, "SELECT id, name, description, COALESCE(loan_days, 0) FROM categories WHERE id = ?", id).
		Scan(&c.ID, &c.Name, &c.Description, &c.LoanDays)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// CategoryByName returns a category by name (case-insensitive).
func (s *Store) CategoryByName(ctx context.Context, name string) (Category, error) {
	var c Category
	err := s.db.QueryRowContext(ctx, "SELECT id, name, description, COALESCE(loan_days, 0) FROM categories WHERE name = ?",
		strings.TrimSpace(name)).Scan(&c.ID, &c.Name, &c.Description, &c.LoanDays)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// SaveCategory adds a category (empty ID) or changes one, and returns its ID.
func (s *Store) SaveCategory(ctx context.Context, c Category, a Actor) (string, error) {
	days := any(nil)
	if c.LoanDays > 0 {
		days = c.LoanDays
	}
	c.Name, c.Description = strings.TrimSpace(c.Name), strings.TrimSpace(c.Description)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if c.ID == "" {
			c.ID = NewID()
			if _, err := tx.ExecContext(ctx, "INSERT INTO categories (id, name, description, loan_days) VALUES (?, ?, ?, ?)",
				c.ID, c.Name, c.Description, days); err != nil {
				return err
			}
			return audit(ctx, tx, s.nowText(), a, AuditCategoryCreated, c.ID, c.Name, false)
		}
		var old Category
		var demo bool
		err := tx.QueryRowContext(ctx, "SELECT name, description, COALESCE(loan_days, 0), demo FROM categories WHERE id = ?", c.ID).
			Scan(&old.Name, &old.Description, &old.LoanDays, &demo)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE categories SET name = ?, description = ?, loan_days = ? WHERE id = ?",
			c.Name, c.Description, days, c.ID); err != nil {
			return err
		}
		return audit(ctx, tx, s.nowText(), a, AuditCategoryUpdated, c.ID,
			changed("name", old.Name, c.Name, "description", old.Description, c.Description, "loan_days", strconv.Itoa(old.LoanDays), strconv.Itoa(c.LoanDays)), demo)
	})
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return "", ErrCategoryTaken
	}
	return c.ID, err
}

// DeleteCategory removes a category. Its equipment stays, without a category.
func (s *Store) DeleteCategory(ctx context.Context, id string, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var name string
		var demo bool
		err := tx.QueryRowContext(ctx, "SELECT name, demo FROM categories WHERE id = ?", id).Scan(&name, &demo)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM categories WHERE id = ?", id); err != nil {
			return err
		}
		return audit(ctx, tx, s.nowText(), a, AuditCategoryDeleted, id, name, demo)
	})
}
