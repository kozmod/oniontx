package mongo

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTransactorSessionWithoutTransaction(t *testing.T) {
	transactor := NewTransactor(NewMongo(nil))

	session, ok := transactor.Session(context.Background())
	require.False(t, ok)
	require.Nil(t, session)
}
