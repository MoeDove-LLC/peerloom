package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"time"

	"modernc.org/sqlite"
)

// SQLite lets one writer in at a time, and its own waiting has no order: under
// load somebody unlucky waits until the time is up. So writers of this process
// queue here, first come first served. It covers every transaction that is not
// read-only and every statement run with Exec on the database itself.
//
// Only what changes records belongs in a transaction. Asking a switch, a router
// or another service comes before it, or everybody else waits for the answer.

// wait is how long a writer queues before it is told to try again.
var wait = 10 * time.Second

// errBusy reports that nothing was saved because others were writing. The web
// handlers recognise it by Busy and answer that a new attempt may work.
type errBusy struct{ cause error }

func (e errBusy) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return "the database is busy: other changes took longer than " + wait.String()
}
func (e errBusy) Unwrap() error { return e.cause }
func (errBusy) Busy() bool      { return true }

// busy marks the refusal SQLite gives while another process, such as a command
// run on the server, holds the lock.
func busy(err error) error {
	var e *sqlite.Error
	if errors.As(err, &e) && (e.Code()&0xff == 5 || e.Code()&0xff == 6) { // SQLITE_BUSY, SQLITE_LOCKED
		return errBusy{err}
	}
	return err
}

type gate chan struct{}

func (g gate) enter(ctx context.Context) error {
	select {
	case g <- struct{}{}:
		return nil
	default:
	}
	late := time.NewTimer(wait)
	defer late.Stop()
	select {
	case g <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-late.C:
		return errBusy{}
	}
}
func (g gate) leave() { <-g }

type connector struct {
	driver.Connector
	gate gate
}

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &conn{sqliteConn: inner.(sqliteConn), gate: c.gate}, nil
}

// sqliteConn is all the driver offers and database/sql looks for.
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

// conn is one connection. database/sql never uses it from two places at once.
type conn struct {
	sqliteConn
	gate gate
	open bool // a transaction is running
	held bool // and it holds the gate
}

// Unwrap gives sql.Conn.Raw the driver's own connection, for a backup.
func (c *conn) Unwrap() driver.Conn { return c.sqliteConn }

func (c *conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if !opts.ReadOnly {
		if err := c.gate.enter(ctx); err != nil {
			return nil, err
		}
		c.held = true
	}
	tx, err := c.sqliteConn.BeginTx(ctx, opts)
	if err != nil {
		c.done()
		return nil, busy(err)
	}
	c.open = true
	return &transaction{tx, c}, nil
}

func (c *conn) done() {
	c.open = false
	if c.held {
		c.held = false
		c.gate.leave()
	}
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !c.open {
		if err := c.gate.enter(ctx); err != nil {
			return nil, err
		}
		defer c.gate.leave()
	}
	res, err := c.sqliteConn.ExecContext(ctx, query, args)
	return res, busy(err)
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.sqliteConn.QueryContext(ctx, query, args)
	return rows, busy(err)
}

func (c *conn) Close() error {
	defer c.done()
	return c.sqliteConn.Close()
}

type transaction struct {
	driver.Tx
	c *conn
}

func (t *transaction) Commit() error {
	defer t.c.done()
	return busy(t.Tx.Commit())
}

func (t *transaction) Rollback() error {
	defer t.c.done()
	return t.Tx.Rollback()
}
