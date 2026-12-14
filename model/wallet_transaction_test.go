package model

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetWalletTransactionsCombinesWalletCreditSources(t *testing.T) {
	testWalletTransactionSources(t)
}

func testWalletTransactionSources(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		require.NoError(t, DB.Exec("DELETE FROM top_ups").Error)
		require.NoError(t, DB.Exec("DELETE FROM affiliate_rewards").Error)
		require.NoError(t, LOG_DB.Exec("DELETE FROM logs").Error)
	})
	require.NoError(t, DB.AutoMigrate(&Redemption{}))
	t.Cleanup(func() { require.NoError(t, DB.Exec("DELETE FROM redemptions").Error) })

	const userId = 901
	require.NoError(t, DB.Create(&TopUp{
		UserId: userId, Amount: 1000, Money: 10, TradeNo: "wallet-ledger-topup",
		PaymentMethod: PaymentMethodStripe, Status: common.TopUpStatusSuccess,
		CreateTime: 100, CompleteTime: 101,
	}).Error)
	redemption := &Redemption{
		UserId: 12, UsedUserId: userId, Name: "wallet-ledger-code", Key: "wallet-ledger-redemption-key",
		Quota: 2000, Status: common.RedemptionCodeStatusUsed, CreatedTime: 110, RedeemedTime: 200,
	}
	require.NoError(t, DB.Create(redemption).Error)
	// A redeemed code remains part of the ledger after administrative deletion.
	require.NoError(t, DB.Delete(redemption).Error)
	require.NoError(t, DB.Create(&Redemption{
		UsedUserId: 902, Key: "other-wallet-code", Status: common.RedemptionCodeStatusUsed,
		Quota: 9000, RedeemedTime: 700,
	}).Error)
	require.NoError(t, DB.Create(&Redemption{
		UsedUserId: userId, Key: "unused-wallet-code", Status: common.RedemptionCodeStatusEnabled,
		Quota: 9000, RedeemedTime: 700,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: userId, Type: LogTypeConsume, Quota: 9000, CreatedAt: 700,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: 902, Type: LogTypeWalletAdjustment, Quota: 9000, CreatedAt: 700,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		UserId: userId, Type: LogTypeWalletAdjustment, Quota: -300, CreatedAt: 300,
		Other: common.MapToJsonStr(map[string]any{
			"wallet_adjustment": map[string]any{"mode": "subtract"},
		}),
	}).Error)
	require.NoError(t, DB.Create(&AffiliateReward{
		TopUpId: 99901, InviteeId: 903, InviterId: userId, RewardQuota: 450,
		Status: AffiliateRewardGranted, CreatedAt: 250,
	}).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId: 902, Amount: 9999, TradeNo: "another-users-topup",
		Status: common.TopUpStatusSuccess, CreateTime: 400,
	}).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId: userId, Amount: 5000, Money: 50, TradeNo: "wallet-ledger-pending-topup",
		PaymentMethod: PaymentMethodStripe, Status: common.TopUpStatusPending,
		CreateTime: 500,
	}).Error)
	require.NoError(t, DB.Create(&TopUp{
		UserId: userId, Amount: 6000, Money: 60, TradeNo: "wallet-ledger-failed-topup",
		PaymentMethod: PaymentMethodStripe, Status: common.TopUpStatusFailed,
		CreateTime: 600,
	}).Error)

	require.NoError(t, DB.Create(&TopUp{
		UserId: userId, Amount: 0, TradeNo: "wallet-zero-topup", Status: common.TopUpStatusSuccess, CreateTime: 800,
	}).Error)
	require.NoError(t, DB.Create(&AffiliateReward{
		TopUpId: 99902, InviterId: userId, RewardQuota: 9000, Status: AffiliateRewardFrozen, CreatedAt: 800,
	}).Error)
	require.NoError(t, DB.Create(&AffiliateReward{
		TopUpId: 99903, InviterId: 902, RewardQuota: 9000, Status: AffiliateRewardGranted, CreatedAt: 800,
	}).Error)

	firstPage, total, err := GetWalletTransactions(userId, &common.PageInfo{Page: 1, PageSize: 2})
	require.NoError(t, err)
	assert.EqualValues(t, 4, total)
	require.Len(t, firstPage, 2)
	assert.Equal(t, WalletTransactionSourceAdmin, firstPage[0].Source)
	assert.EqualValues(t, -300, firstPage[0].Amount)
	assert.Equal(t, "subtract", firstPage[0].AdjustmentMode)
	assert.Equal(t, WalletTransactionSourceAffiliate, firstPage[1].Source)
	assert.EqualValues(t, 450, firstPage[1].Amount)
	assert.Empty(t, firstPage[1].TradeNo)

	secondPage, total, err := GetWalletTransactions(userId, &common.PageInfo{Page: 2, PageSize: 2})
	require.NoError(t, err)
	assert.EqualValues(t, 4, total)
	require.Len(t, secondPage, 2)
	assert.Equal(t, WalletTransactionSourceRedemption, secondPage[0].Source)
	assert.EqualValues(t, 2000, secondPage[0].Amount)
	assert.Equal(t, "RED-"+strconv.Itoa(redemption.Id), secondPage[0].TradeNo)
	assert.Equal(t, WalletTransactionSourceTopUp, secondPage[1].Source)
	assert.Equal(t, "wallet-ledger-topup", secondPage[1].TradeNo)
	assert.Equal(t, PaymentMethodStripe, secondPage[1].PaymentMethod)
	assert.EqualValues(t, common.QuotaFromFloat(10*common.QuotaPerUnit), secondPage[1].Amount)
	assert.Equal(t, common.TopUpStatusSuccess, secondPage[1].Status)
}

// Wallet migration fixtures match the affected tables in v1.0.0-rc.49.
type walletLegacyLog struct {
	Id                int    `json:"id" gorm:"index:idx_created_at_id,priority:2;index:idx_user_id_id,priority:2"`
	UserId            int    `json:"user_id" gorm:"index;index:idx_user_id_id,priority:1"`
	CreatedAt         int64  `json:"created_at" gorm:"bigint;index:idx_created_at_id,priority:1;index:idx_created_at_type"`
	Type              int    `json:"type" gorm:"index:idx_created_at_type"`
	Content           string `json:"content"`
	Username          string `json:"username" gorm:"index;index:index_username_model_name,priority:2;default:''"`
	TokenName         string `json:"token_name" gorm:"index;default:''"`
	ModelName         string `json:"model_name" gorm:"index;index:index_username_model_name,priority:1;default:''"`
	Quota             int    `json:"quota" gorm:"default:0"`
	PromptTokens      int    `json:"prompt_tokens" gorm:"default:0"`
	CompletionTokens  int    `json:"completion_tokens" gorm:"default:0"`
	UseTime           int    `json:"use_time" gorm:"default:0"`
	IsStream          bool   `json:"is_stream"`
	ChannelId         int    `json:"channel" gorm:"index"`
	ChannelName       string `json:"channel_name" gorm:"->"`
	TokenId           int    `json:"token_id" gorm:"default:0;index"`
	Group             string `json:"group" gorm:"index"`
	Ip                string `json:"ip" gorm:"index;default:''"`
	RequestId         string `json:"request_id,omitempty" gorm:"type:varchar(64);index:idx_logs_request_id;default:''"`
	UpstreamRequestId string `json:"upstream_request_id,omitempty" gorm:"type:varchar(128);index:idx_logs_upstream_request_id;default:''"`
	Other             string `json:"other"`
}

type walletLegacyRedemption struct {
	Id           int            `json:"id"`
	UserId       int            `json:"user_id"`
	Key          string         `json:"key" gorm:"type:char(32);uniqueIndex"`
	Status       int            `json:"status" gorm:"default:1"`
	Name         string         `json:"name" gorm:"index"`
	Quota        int            `json:"quota" gorm:"default:100"`
	CreatedTime  int64          `json:"created_time" gorm:"bigint"`
	RedeemedTime int64          `json:"redeemed_time" gorm:"bigint"`
	Count        int            `json:"count" gorm:"-:all"` // only for api request
	UsedUserId   int            `json:"used_user_id"`
	DeletedAt    gorm.DeletedAt `gorm:"index"`
	ExpiredTime  int64          `json:"expired_time" gorm:"bigint"` // 过期时间，0 表示不过期
}

type walletLegacyTopUp struct {
	Id              int     `json:"id"`
	UserId          int     `json:"user_id" gorm:"index"`
	Amount          int64   `json:"amount"`
	Money           float64 `json:"money"`
	TradeNo         string  `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod   string  `json:"payment_method" gorm:"type:varchar(50)"`
	PaymentProvider string  `json:"payment_provider" gorm:"type:varchar(50);default:''"`
	CreateTime      int64   `json:"create_time"`
	CompleteTime    int64   `json:"complete_time"`
	Status          string  `json:"status"`
}

// The referral table was introduced after rc.49; this is its pre-index schema.
type walletLegacyAffiliateReward struct {
	Id          int     `json:"id"`
	TopUpId     int     `json:"top_up_id" gorm:"uniqueIndex"`
	InviteeId   int     `json:"invitee_id" gorm:"index"`
	InviterId   int     `json:"inviter_id" gorm:"index"`
	Sequence    int     `json:"sequence"`
	BaseQuota   int     `json:"base_quota"`
	RewardQuota int     `json:"reward_quota"`
	Ratio       float64 `json:"ratio"`
	Status      string  `json:"status" gorm:"type:varchar(20);index"`
	CreatedAt   int64   `json:"created_at" gorm:"autoCreateTime"`
}

type walletPreviousTopUp struct {
	Legacy           walletLegacyTopUp `gorm:"embedded"`
	InvoiceIssued    bool
	InvoiceAvailable bool
	RedemptionId     *int `gorm:"uniqueIndex"`
}

func (walletPreviousTopUp) TableName() string         { return "top_ups" }
func (walletLegacyTopUp) TableName() string           { return "top_ups" }
func (walletLegacyAffiliateReward) TableName() string { return "affiliate_rewards" }

func (walletLegacyLog) TableName() string        { return "logs" }
func (walletLegacyRedemption) TableName() string { return "redemptions" }

func TestWalletTransactionIndexMigrations(t *testing.T) {
	previousDB, previousLogDB := DB, LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousPath := common.SQLitePath
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMainType, previousLogType)
		common.SQLitePath = previousPath
		initCol()
	})
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var mainDSN, logDSN string
			switch dialect {
			case "sqlite":
				mainDSN, logDSN = "local", "local"
			case "mysql":
				mainDSN, logDSN = os.Getenv("TEST_MYSQL_DSN"), os.Getenv("TEST_LOG_MYSQL_DSN")
			case "postgres":
				mainDSN, logDSN = os.Getenv("TEST_POSTGRES_DSN"), os.Getenv("TEST_LOG_POSTGRES_DSN")
			}
			if mainDSN == "" {
				t.Skip("test database DSN is not configured")
			}
			common.SQLitePath = filepath.Join(t.TempDir(), "main.db")
			t.Setenv("WALLET_TEST_DSN", mainDSN)
			db, kind, err := chooseDB("WALLET_TEST_DSN", false)
			require.NoError(t, err)
			mainSQL, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, mainSQL.Close()) })
			logs := db
			if logDSN != "" {
				common.SQLitePath = filepath.Join(t.TempDir(), "logs.db")
				t.Setenv("WALLET_TEST_LOG_DSN", logDSN)
				logs, _, err = chooseDB("WALLET_TEST_LOG_DSN", true)
				require.NoError(t, err)
				logSQL, err := logs.DB()
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, logSQL.Close()) })
			}
			DB, LOG_DB = db, logs
			common.SetDatabaseTypes(kind, kind)
			initCol()
			var version string
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("%s; separate log database: %t", version, logDSN != "")

			require.NoError(t, db.Migrator().DropTable(&TopUp{}, &AffiliateReward{}, &Redemption{}))
			require.NoError(t, logs.Migrator().DropTable(&Log{}))
			t.Cleanup(func() {
				require.NoError(t, db.Migrator().DropTable(&TopUp{}, &AffiliateReward{}, &Redemption{}))
				require.NoError(t, logs.Migrator().DropTable(&Log{}))
			})
			for _, scenario := range []string{"fresh", "upgrade_rc49", "upgrade_previous"} {
				t.Run(scenario, func(t *testing.T) {
					require.NoError(t, db.Migrator().DropTable(&TopUp{}, &AffiliateReward{}, &Redemption{}))
					require.NoError(t, logs.Migrator().DropTable(&Log{}))
					if scenario != "fresh" {
						if scenario == "upgrade_rc49" {
							require.NoError(t, db.AutoMigrate(&walletLegacyTopUp{}))
						} else {
							require.NoError(t, db.AutoMigrate(&walletPreviousTopUp{}, &walletLegacyAffiliateReward{}))
							require.NoError(t, db.Create(&walletLegacyAffiliateReward{
								InviterId: 999, TopUpId: 1, RewardQuota: 50, Status: AffiliateRewardGranted, CreatedAt: 126,
							}).Error)
						}
						for i, status := range []string{common.TopUpStatusSuccess, common.TopUpStatusPending, common.TopUpStatusFailed, common.TopUpStatusExpired} {
							require.NoError(t, db.Create(&walletLegacyTopUp{
								UserId: 999, Amount: 1, Money: 1, TradeNo: "legacy-topup-" + strconv.Itoa(i), Status: status,
								PaymentMethod: PaymentMethodStripe, CreateTime: 125,
							}).Error)
						}
						require.NoError(t, db.AutoMigrate(&walletLegacyRedemption{}))
						require.NoError(t, logs.AutoMigrate(&walletLegacyLog{}))
						require.NoError(t, db.Create(&walletLegacyRedemption{
							UsedUserId: 999, Key: "legacy-wallet-code", Status: common.RedemptionCodeStatusUsed,
							Quota: 500, RedeemedTime: 123,
						}).Error)
						require.NoError(t, logs.Create(&walletLegacyLog{
							UserId: 999, Type: LogTypeWalletAdjustment, CreatedAt: 124,
							Quota: -200, RequestId: "legacy-adjustment", Other: `{"wallet_adjustment":{"mode":"subtract"}}`,
						}).Error)
					}
					recorder := &migrationSQLRecorder{}
					for pass := range 2 {
						recorder.reset()
						require.NoError(t, db.Session(&gorm.Session{Logger: recorder}).AutoMigrate(&TopUp{}, &AffiliateReward{}, &Redemption{}))
						require.NoError(t, logs.Session(&gorm.Session{Logger: recorder}).AutoMigrate(&Log{}))
						if pass == 1 {
							assert.Empty(t, recorder.schemaMutations(), "repeated startup must leave the schema unchanged")
						}
					}
					assert.True(t, db.Migrator().HasIndex(&Redemption{}, "idx_redemptions_user_status_time_id"))
					assert.True(t, logs.Migrator().HasIndex(&Log{}, "idx_logs_user_type_created_id"))
					assert.True(t, logs.Migrator().HasIndex(&Log{}, "idx_user_id_id"))
					assert.True(t, logs.Migrator().HasIndex(&Log{}, "idx_created_at_id"))
					assert.True(t, db.Migrator().HasIndex(&TopUp{}, "idx_topups_user_status_time_id"))
					assert.True(t, db.Migrator().HasIndex(&AffiliateReward{}, "idx_rewards_inviter_status_time_id"))
					if scenario != "fresh" {
						records, total, err := GetWalletTransactions(999, &common.PageInfo{Page: 1, PageSize: 10})
						require.NoError(t, err)
						expectedTotal := 3
						if scenario == "upgrade_previous" {
							expectedTotal = 4
						}
						require.Len(t, records, expectedTotal)
						assert.EqualValues(t, expectedTotal, total)
						if scenario == "upgrade_previous" {
							assert.EqualValues(t, 50, records[0].Amount)
							assert.Equal(t, WalletTransactionSourceAffiliate, records[0].Source)
							records = records[1:]
						}
						assert.Equal(t, "legacy-topup-0", records[0].TradeNo)
						assert.EqualValues(t, common.QuotaPerUnit, records[0].Amount)
						assert.EqualValues(t, -200, records[1].Amount)
						assert.Equal(t, "admin-legacy-adjustment", records[1].Id)
						assert.Equal(t, "subtract", records[1].AdjustmentMode)
						assert.EqualValues(t, 500, records[2].Amount)
						var orders []TopUp
						require.NoError(t, db.Order("id").Find(&orders).Error)
						require.Len(t, orders, 4)
						for i, status := range []string{common.TopUpStatusSuccess, common.TopUpStatusPending, common.TopUpStatusFailed, common.TopUpStatusExpired} {
							assert.Equal(t, status, orders[i].Status)
						}
						require.Error(t, db.Create(&TopUp{TradeNo: "legacy-topup-0"}).Error, "order numbers must remain unique")
						if scenario == "upgrade_previous" {
							require.Error(t, db.Create(&AffiliateReward{TopUpId: 1}).Error, "a top-up must retain at most one referral reward")
						}
						require.Error(t, db.Create(&Redemption{Key: "legacy-wallet-code"}).Error, "redemption keys must remain unique")
					}
					t.Run("ledger", testWalletTransactionSources)
					t.Run("cursor", testWalletCursorPagination)
				})
			}
		})
	}
}

func TestGetWalletTransactionPage(t *testing.T) {
	testWalletCursorPagination(t)
}

func testWalletCursorPagination(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&Redemption{}))
	t.Cleanup(func() {
		require.NoError(t, DB.Exec("DELETE FROM top_ups").Error)
		require.NoError(t, DB.Exec("DELETE FROM redemptions").Error)
		require.NoError(t, DB.Exec("DELETE FROM affiliate_rewards").Error)
		require.NoError(t, LOG_DB.Exec("DELETE FROM logs").Error)
	})
	const userID = 701
	for _, id := range []int{9, 10, 11} {
		require.NoError(t, DB.Create(&TopUp{Id: id, UserId: userID, Amount: 1, TradeNo: "cursor-topup-" + strconv.Itoa(id), Status: common.TopUpStatusSuccess, CreateTime: 500}).Error)
	}
	for _, id := range []int{9, 10} {
		require.NoError(t, DB.Create(&Redemption{Id: id, UsedUserId: userID, Key: "cursor-code-" + strconv.Itoa(id), Status: common.RedemptionCodeStatusUsed, Quota: 100, RedeemedTime: 500}).Error)
		require.NoError(t, LOG_DB.Create(&Log{Id: id, UserId: userID, Type: LogTypeWalletAdjustment, Quota: -10, CreatedAt: 500}).Error)
		require.NoError(t, DB.Create(&AffiliateReward{Id: id, TopUpId: 900 + id, InviterId: userID, RewardQuota: 10, Status: AffiliateRewardGranted, CreatedAt: 500}).Error)
	}
	oldCode := Redemption{Id: 11, UsedUserId: userID, Key: "cursor-old-code", Status: common.RedemptionCodeStatusUsed, Quota: 100, RedeemedTime: 100}
	require.NoError(t, DB.Create(&oldCode).Error)
	require.NoError(t, DB.Delete(&oldCode).Error)
	// Invoice-backed redemptions are shown only once, through their top-up order.
	represented := Redemption{Id: 12, UsedUserId: userID, Key: "cursor-represented", Status: common.RedemptionCodeStatusUsed, Quota: 200, RedeemedTime: 90}
	require.NoError(t, DB.Create(&represented).Error)
	require.NoError(t, DB.Create(&TopUp{Id: 12, UserId: userID, Amount: 200, RedemptionId: &represented.Id, TradeNo: "cursor-redemption-order", PaymentMethod: PaymentMethodRedemption, Status: common.TopUpStatusSuccess, CreateTime: 90}).Error)

	first, err := GetWalletTransactionPage(userID, 3, "")
	require.NoError(t, err)
	require.Len(t, first.Items, 3)
	assert.True(t, first.HasMore)
	require.NotEmpty(t, first.NextCursor)
	assert.Equal(t, []string{"topup-11", "topup-10", "topup-9"}, []string{first.Items[0].Id, first.Items[1].Id, first.Items[2].Id})
	// Inserts ahead of the boundary do not reorder the next page, even when
	// that source did not contribute to the first page.
	require.NoError(t, DB.Create(&AffiliateReward{Id: 12, TopUpId: 999, InviterId: userID, RewardQuota: 10, Status: AffiliateRewardGranted, CreatedAt: 600}).Error)
	require.NoError(t, DB.Where("id = ?", 9).Delete(&Redemption{}).Error)
	wantPages := [][]string{{"redemption-10", "redemption-9", "admin-10"}, {"admin-9", "affiliate-10", "affiliate-9"}, {"redemption-11", "topup-12"}}
	cursor := first.NextCursor
	for pageIndex, want := range wantPages {
		page, err := GetWalletTransactionPage(userID, 3, cursor)
		require.NoError(t, err)
		ids := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			ids = append(ids, item.Id)
		}
		assert.Equal(t, want, ids)
		assert.Equal(t, pageIndex < len(wantPages)-1, page.HasMore)
		cursor = page.NextCursor
	}
	assert.Empty(t, cursor)
	again, err := GetWalletTransactionPage(userID, 3, first.NextCursor)
	require.NoError(t, err)
	assert.Equal(t, "redemption-10", again.Items[0].Id)
	empty, err := GetWalletTransactionPage(702, 3, "")
	require.NoError(t, err)
	assert.Empty(t, empty.Items)
	assert.False(t, empty.HasMore)
	_, err = GetWalletTransactionPage(702, 3, first.NextCursor)
	require.Error(t, err)
	for _, tc := range []struct {
		size   int
		cursor string
	}{
		{0, ""}, {101, ""}, {3, "invalid!"},
		{3, base64.RawURLEncoding.EncodeToString([]byte("null"))},
		{3, base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"u":701}`))},
		{3, base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"u":701,"p":[{"t":-1,"i":9}]}`))},
	} {
		_, err := GetWalletTransactionPage(userID, tc.size, tc.cursor)
		require.Error(t, err)
	}
}

func TestWalletCursorClickHouse(t *testing.T) {
	dsn := os.Getenv("TEST_CLICKHOUSE_DSN")
	if dsn == "" {
		t.Skip("TEST_CLICKHOUSE_DSN is not configured")
	}
	previousDB, previousLogDB := DB, LOG_DB
	previousPath := common.SQLitePath
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SQLitePath = previousPath
		common.SetDatabaseTypes(mainType, logType)
		initCol()
	})
	common.SQLitePath = filepath.Join(t.TempDir(), "wallet-main.db")
	t.Setenv("WALLET_TEST_DSN", "local")
	db, _, err := chooseDB("WALLET_TEST_DSN", false)
	require.NoError(t, err)
	t.Setenv("WALLET_TEST_LOG_DSN", dsn)
	logs, _, err := chooseDB("WALLET_TEST_LOG_DSN", true)
	require.NoError(t, err)
	for _, conn := range []*gorm.DB{db, logs} {
		sqlDB, err := conn.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	}
	DB, LOG_DB = db, logs
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeClickHouse)
	initCol()
	require.NoError(t, db.AutoMigrate(&TopUp{}, &Redemption{}, &AffiliateReward{}))
	require.NoError(t, logs.Exec("DROP TABLE IF EXISTS logs").Error)
	require.NoError(t, logs.Exec(clickHouseLogCreateTableSQL(0)).Error)
	t.Cleanup(func() { require.NoError(t, logs.Exec("DROP TABLE logs").Error) })
	var version string
	require.NoError(t, logs.Raw("SELECT version()").Scan(&version).Error)
	t.Logf("ClickHouse %s; independent SQLite main database", version)
	require.NoError(t, db.Create(&TopUp{UserId: 701, Amount: 1, TradeNo: "clickhouse-wallet", Status: common.TopUpStatusSuccess, CreateTime: 501}).Error)
	require.NoError(t, logs.Create(&[]Log{
		{UserId: 701, Type: LogTypeWalletAdjustment, RequestId: "a", CreatedAt: 500, Quota: 10},
		{UserId: 701, Type: LogTypeWalletAdjustment, RequestId: "c", CreatedAt: 500, Quota: -10},
		{UserId: 701, Type: LogTypeWalletAdjustment, RequestId: "b", CreatedAt: 500, Quota: 20},
		{UserId: 701, Type: LogTypeConsume, RequestId: "excluded", CreatedAt: 600, Quota: 999},
	}).Error)
	cursor := ""
	for index, want := range []string{"topup-1", "admin-c", "admin-b", "admin-a"} {
		page, err := GetWalletTransactionPage(701, 1, cursor)
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.Equal(t, want, page.Items[0].Id)
		assert.Equal(t, index < 3, page.HasMore)
		cursor = page.NextCursor
	}
	assert.Empty(t, cursor)
}
