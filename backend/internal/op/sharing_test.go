package op

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSharingVisits(t *testing.T) {
	old := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() { conf.Conf = old })
	database, err := gorm.Open(sqlite.Open(conf.Conf.Database.DBFile), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := database.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	db.Init(database)
	t.Cleanup(db.Close)

	s := &model.Sharing{
		SharingDB: &model.SharingDB{ID: "last-visit", MaxAccessed: 1},
		Creator:   &model.User{ID: 1, Permission: 1 << 14},
		Files:     []string{"/file"},
	}
	if _, err := CreateSharing(s); err != nil {
		t.Fatal(err)
	}
	// A count from an old read must not undo newer edits.
	if err := database.Model(s.SharingDB).Update("remark", "edited").Error; err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	const visitors = 12
	start := make(chan struct{})
	result := make([]error, visitors)
	for i := range visitors {
		wg.Go(func() {
			<-start
			result[i] = CountSharingAccess(s, fmt.Sprint(i))
		})
	}
	close(start)
	wg.Wait()
	winner := ""
	for i, err := range result {
		if err == nil {
			if winner != "" {
				t.Fatal("multiple visitors claimed the last visit")
			}
			winner = fmt.Sprint(i)
		} else if !errors.Is(err, errs.InvalidSharing) {
			t.Fatal(err)
		}
	}
	if winner == "" {
		t.Fatal("no visitor was admitted")
	}
	saved, err := db.GetSharingById(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Accessed != 1 || saved.Remark != "edited" {
		t.Fatalf("saved sharing: %+v", saved)
	}
	s.SharingDB = saved
	if !SharingValidFor(s, winner) || SharingValidFor(s, "new") || s.Valid() {
		t.Fatal("the last visitor should be able to finish their visit")
	}
	if err := CountSharingAccess(s, winner); err != nil {
		t.Fatal(err)
	}
	s.Disabled = true
	if SharingValidFor(s, winner) {
		t.Fatal("disabled sharing was still available")
	}
	s.Disabled = false
	past := time.Now().Add(-time.Minute)
	s.Expires = &past
	if SharingValidFor(s, winner) {
		t.Fatal("expired sharing was still available")
	}
	s.Expires = nil
	visits.Del(s.ID + ":" + winner)
	if SharingValidFor(s, winner) {
		t.Fatal("quota was not enforced after expiry of the visit")
	}

	// Parallel thumbnail, list and content requests for one visitor count once.
	s.Accessed = 0
	s.MaxAccessed = 0
	if err := UpdateSharing(s.ID, s); err != nil {
		t.Fatal(err)
	}
	for range visitors {
		wg.Go(func() {
			if err := CountSharingAccess(s, "one-browser"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	saved, err = db.GetSharingById(s.ID)
	if err != nil || saved.Accessed != 1 {
		t.Fatalf("same IP: %+v, %v", saved, err)
	}
	if err := DeleteSharing(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSharing(s); err != nil {
		t.Fatal(err)
	}
	if alreadyVisited(s.ID, "one-browser") {
		t.Fatal("new sharing inherited an old visit")
	}
}
