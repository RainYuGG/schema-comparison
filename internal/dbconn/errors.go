package dbconn

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-sql-driver/mysql"
	"github.com/sijms/go-ora/v2/network"
)

// Driver errors can include DSNs or metadata. Persist only the class/code.
func SafeError(err error) string {
	var ora *network.OracleError
	var maria *mysql.MySQLError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "query timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.As(err, &ora):
		return fmt.Sprintf("ORA-%05d", ora.ErrCode)
	case errors.As(err, &maria):
		return fmt.Sprintf("MariaDB error %d", maria.Number)
	default:
		return "database connection, query or staging failure"
	}
}
