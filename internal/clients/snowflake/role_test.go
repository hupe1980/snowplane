package snowflake

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestRoleSessionIsolation(t *testing.T) {
	t.Parallel()
	for _, fail := range []string{"switch", "restore", "neither"} {
		t.Run(fail, func(t *testing.T) {
			t.Parallel()
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()
			c := &Client{db: db}
			mock.ExpectQuery("SELECT CURRENT_ROLE()").WillReturnRows(sqlmock.NewRows([]string{"ROLE"}).AddRow("BASE"))
			use := mock.ExpectExec(`USE ROLE "SCOPED"`)
			if fail == "switch" {
				use.WillReturnError(context.DeadlineExceeded)
				mock.ExpectClose()
			} else {
				use.WillReturnResult(sqlmock.NewResult(0, 0))
				restore := mock.ExpectExec(`USE ROLE "BASE"`)
				if fail == "restore" {
					restore.WillReturnError(errors.New("restore failed"))
					mock.ExpectClose()
				} else {
					restore.WillReturnResult(sqlmock.NewResult(0, 0))
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			_, cleanup, err := c.WithRole(ctx, "SCOPED")
			cancel()
			if fail == "switch" {
				require.ErrorIs(t, err, ErrRoleSwitchFailed)
				require.Nil(t, cleanup)
			} else {
				require.NoError(t, err)
				cleanup(ctx)
			}
			require.NoError(t, mock.ExpectationsWereMet())
			if fail == "neither" {
				require.Equal(t, 1, db.Stats().Idle, "reusable only after restoration")
			} else {
				require.Zero(t, db.Stats().OpenConnections, "uncertain role must never reenter pool")
			}
		})
	}
}
