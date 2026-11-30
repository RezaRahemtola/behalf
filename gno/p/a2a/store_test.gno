package a2a

import (
	"testing"

	"gno.land/p/nt/uassert/v0"
	"gno.land/p/nt/urequire/v0"
)

func TestSubmitGet(t *testing.T) {
	s := NewStore()
	task, err := s.Submit("", "g1client", "g1prov", "echo", "ctx", "h", "u", 99, 100)
	urequire.NoError(t, err)
	uassert.Equal(t, "t-1", task.ID)
	uassert.Equal(t, string(StateSubmitted), string(task.State))
	uassert.Equal(t, 1, len(task.History))
	uassert.Equal(t, int64(100), task.History[0].At)

	got, ok := s.Get("t-1")
	uassert.True(t, ok)
	uassert.Equal(t, "echo", got.Skill)
	_, ok = s.Get("nope")
	uassert.False(t, ok)

	t2, err := s.Submit("", "c", "p", "s", "", "", "", 0, 100)
	urequire.NoError(t, err)
	uassert.Equal(t, "t-2", t2.ID)
}

func TestSubmitExplicitAndDuplicate(t *testing.T) {
	s := NewStore()
	_, err := s.Submit("uuid-1", "c", "p", "s", "", "", "", 0, 1)
	urequire.NoError(t, err)
	_, err = s.Submit("uuid-1", "c", "p", "s", "", "", "", 0, 1)
	uassert.Error(t, err)
	g, err := s.Submit("", "c", "p", "s", "", "", "", 0, 1)
	urequire.NoError(t, err)
	uassert.Equal(t, "t-1", g.ID)
}

func TestGeneratedSkipsTakenID(t *testing.T) {
	s := NewStore()
	_, err := s.Submit("t-1", "c", "p", "s", "", "", "", 0, 1)
	urequire.NoError(t, err)
	g, err := s.Submit("", "c", "p", "s", "", "", "", 0, 1)
	urequire.NoError(t, err)
	uassert.Equal(t, "t-2", g.ID)
}

func TestMove(t *testing.T) {
	s := NewStore()
	s.Submit("a", "c", "p", "s", "", "", "", 0, 10)
	urequire.NoError(t, s.Move("a", StateWorking, "go", 11))
	urequire.NoError(t, s.Move("a", StateCompleted, "done", 12))

	task, _ := s.Get("a")
	uassert.Equal(t, string(StateCompleted), string(task.State))
	uassert.Equal(t, 3, len(task.History))
	uassert.Equal(t, string(StateSubmitted), string(task.History[0].State))
	uassert.Equal(t, string(StateWorking), string(task.History[1].State))
	uassert.Equal(t, "go", task.History[1].Note)
	uassert.Equal(t, int64(12), task.History[2].At)

	err := s.Move("a", StateWorking, "again", 13)
	uassert.Error(t, err)
	task, _ = s.Get("a")
	uassert.Equal(t, string(StateCompleted), string(task.State))
	uassert.Equal(t, 3, len(task.History))

	uassert.Error(t, s.Move("missing", StateWorking, "", 1))
}

func TestSetArtifact(t *testing.T) {
	s := NewStore()
	s.Submit("a", "c", "p", "s", "", "", "", 0, 10)
	urequire.NoError(t, s.SetArtifact("a", "hh", "uu"))
	task, _ := s.Get("a")
	uassert.Equal(t, "hh", task.ArtifactHash)
	uassert.Equal(t, "uu", task.ArtifactURI)
	uassert.Error(t, s.SetArtifact("zz", "h", "u"))
}

func TestListInsertionOrder(t *testing.T) {
	s := NewStore()
	s.Submit("zzz", "c", "p", "s", "", "", "", 0, 1)
	s.Submit("", "c", "p", "s", "", "", "", 0, 1)
	s.Submit("aaa", "c", "p", "s", "", "", "", 0, 1)
	s.Submit("", "c", "p", "s", "", "", "", 0, 1)

	all := s.List(0, 10)
	uassert.Equal(t, 4, len(all))
	want := []string{"zzz", "t-1", "aaa", "t-2"}
	for i, id := range want {
		uassert.Equal(t, id, all[i].ID)
	}
	page := s.List(1, 2)
	uassert.Equal(t, 2, len(page))
	uassert.Equal(t, "t-1", page[0].ID)
	uassert.Equal(t, "aaa", page[1].ID)
	uassert.Equal(t, 0, len(s.List(10, 5)))
	uassert.Equal(t, 0, len(s.List(0, 0)))
	uassert.Equal(t, 0, len(s.List(-1, 5)))
}

func TestSetArtifactTerminal(t *testing.T) {
	s := NewStore()
	s.Submit("a", "c", "p", "s", "", "", "", 0, 10)
	urequire.NoError(t, s.Move("a", StateCompleted, "", 11))
	uassert.Error(t, s.SetArtifact("a", "h", "u"))
	task, _ := s.Get("a")
	uassert.Equal(t, "", task.ArtifactHash)
}

func TestSetPayment(t *testing.T) {
	s := NewStore()
	s.Submit("a", "c", "p", "s", "", "", "", 0, 10)
	urequire.NoError(t, s.SetPayment("a", "pay"))
	task, _ := s.Get("a")
	uassert.Equal(t, "pay", task.PaymentID)
	uassert.Error(t, s.SetPayment("zz", "pay"))
}

func TestReturnedTasksAreCopies(t *testing.T) {
	s := NewStore()
	sub, _ := s.Submit("a", "c", "p", "s", "", "", "", 0, 10)
	sub.State = StateCompleted
	sub.History[0].Note = "x"
	got, _ := s.Get("a")
	uassert.Equal(t, string(StateSubmitted), string(got.State))
	uassert.Equal(t, "", got.History[0].Note)
	got.State = StateFailed
	got.History = append(got.History, Event{State: StateFailed})
	got.History[0].Note = "y"
	l := s.List(0, 1)
	l[0].State = StateFailed
	l[0].History[0].Note = "z"
	again, _ := s.Get("a")
	uassert.Equal(t, string(StateSubmitted), string(again.State))
	uassert.Equal(t, 1, len(again.History))
	uassert.Equal(t, "", again.History[0].Note)
	urequire.NoError(t, s.Move("a", StateWorking, "", 11))
}
