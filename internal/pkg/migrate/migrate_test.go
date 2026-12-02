package migrate

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// TestEnsureVersionTableCreatesAndSeeds 验证 ClickHouse 版本表缺失时先建表并写入初始版本行。
func TestEnsureVersionTableCreatesAndSeeds(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("new sqlmock: %v", err)
	}
	defer db.Close()

	m := &Migrator{db: db}
	mock.ExpectExec(regexp.QuoteMeta("CREATE TABLE IF NOT EXISTS goose_db_version")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT count() FROM goose_db_version")).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO goose_db_version (version_id, is_applied, tstamp) VALUES (0, true, now())")).
		WillReturnResult(sqlmock.NewResult(0, 1))

	if err := m.ensureVersionTable(); err != nil {
		t.Fatalf("ensureVersionTable: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

// TestEnsureVersionTableSkipsSeeded 验证已存在初始版本行时不重复写入。
func TestEnsureVersionTableSkipsSeeded(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("new sqlmock: %v", err)
	}
	defer db.Close()

	m := &Migrator{db: db}
	mock.ExpectExec(regexp.QuoteMeta("CREATE TABLE IF NOT EXISTS goose_db_version")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT count() FROM goose_db_version")).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT count() > 0 FROM goose_db_version WHERE version_id = 0 AND is_applied = true")).
		WillReturnRows(sqlmock.NewRows([]string{"has_applied"}).AddRow(true))

	if err := m.ensureVersionTable(); err != nil {
		t.Fatalf("ensureVersionTable: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

// TestEnsureVersionTablePropagatesCreateError 验证建表失败时错误向上返回。
func TestEnsureVersionTablePropagatesCreateError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("new sqlmock: %v", err)
	}
	defer db.Close()

	m := &Migrator{db: db}
	mock.ExpectExec(regexp.QuoteMeta("CREATE TABLE IF NOT EXISTS goose_db_version")).WillReturnError(errors.New("clickhouse down"))

	if err := m.ensureVersionTable(); err == nil {
		t.Fatal("ensureVersionTable error = nil, want the create failure")
	}
}
