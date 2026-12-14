package model

import (
	"encoding/base64"
	"fmt"
	"sort"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const walletTransactionQueryHardLimit = 10000

const (
	WalletTransactionSourceTopUp      = "online_topup"
	WalletTransactionSourceRedemption = "redemption"
	WalletTransactionSourceAdmin      = "admin_adjustment"
	WalletTransactionSourceAffiliate  = "affiliate_reward"
)

// Source order is part of cursor version 1 and breaks ties between tables.
const (
	walletCursorTopUp = iota
	walletCursorRedemption
	walletCursorAdjustment
	walletCursorAffiliate
	walletCursorSourceCount
)

type WalletTransactionPage struct {
	Items      []*WalletTransaction `json:"items"`
	HasMore    bool                 `json:"has_more"`
	NextCursor string               `json:"next_cursor,omitempty"`
}

type walletTransactionPosition struct {
	Time      int64  `json:"t"`
	ID        int    `json:"i"`
	RequestID string `json:"r,omitempty"`
}

type walletTransactionCursor struct {
	Version   int                                                 `json:"v"`
	UserID    int                                                 `json:"u"`
	Positions [walletCursorSourceCount]*walletTransactionPosition `json:"p"`
}

// GetWalletTransactionPage seeks independently in each source and only loads
// one page plus a lookahead. It never counts the user's full history.
func GetWalletTransactionPage(userID, pageSize int, encodedCursor string) (*WalletTransactionPage, error) {
	if pageSize < 1 || pageSize > 100 || len(encodedCursor) > 2048 {
		return nil, common.NewMessage("Invalid parameters")
	}
	var cursor walletTransactionCursor
	if encodedCursor != "" {
		data, err := base64.RawURLEncoding.DecodeString(encodedCursor)
		if err != nil || common.Unmarshal(data, &cursor) != nil || cursor.Version != 1 || cursor.UserID != userID {
			return nil, common.NewMessage("Invalid parameters")
		}
		for source, position := range cursor.Positions {
			if position == nil {
				continue
			}
			if position.Time < 0 || position.ID < 0 || len(position.RequestID) > 64 {
				return nil, common.NewMessage("Invalid parameters")
			}
			if source == walletCursorAdjustment && common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
				if position.RequestID == "" {
					return nil, common.NewMessage("Invalid parameters")
				}
			} else if position.ID == 0 {
				return nil, common.NewMessage("Invalid parameters")
			}
		}
	}
	cursor.Version, cursor.UserID = 1, userID
	records, _, err := queryWalletTransactions(userID, pageSize+1, &cursor)
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.CreateTime != b.CreateTime {
			return a.CreateTime > b.CreateTime
		}
		if a.cursorSource != b.cursorSource {
			return a.cursorSource < b.cursorSource
		}
		if a.cursorSource == walletCursorAdjustment && common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			return a.position.RequestID > b.position.RequestID
		}
		return a.position.ID > b.position.ID
	})
	page := &WalletTransactionPage{Items: records, HasMore: len(records) > pageSize}
	if !page.HasMore {
		return page, nil
	}
	page.Items = records[:pageSize]
	// Advance only through rows actually returned, retaining each other source's
	// watermark so records fetched for lookahead are not skipped.
	for _, record := range page.Items {
		position := record.position
		cursor.Positions[record.cursorSource] = &position
	}
	data, err := common.Marshal(cursor)
	if err != nil {
		return nil, err
	}
	page.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	return page, nil
}

func (cursor *walletTransactionCursor) before(query *gorm.DB, source int, timeColumn string, clickHouse bool) *gorm.DB {
	if cursor == nil {
		return query
	}
	// Keep newly inserted records ahead of the last page out of subsequent pages,
	// including sources that have not yet contributed an item.
	boundarySource := -1
	var boundary *walletTransactionPosition
	for index, position := range cursor.Positions {
		if position != nil && (boundary == nil || position.Time <= boundary.Time) {
			boundary, boundarySource = position, index
		}
	}
	if boundary != nil {
		if source < boundarySource {
			query = query.Where(timeColumn+" < ?", boundary.Time)
		} else {
			query = query.Where(timeColumn+" <= ?", boundary.Time)
		}
	}
	position := cursor.Positions[source]
	if position == nil {
		return query
	}
	if clickHouse {
		return query.Where("("+timeColumn+", request_id) < (?, ?)", position.Time, position.RequestID)
	}
	return query.Where("("+timeColumn+", id) < (?, ?)", position.Time, position.ID)
}

type WalletTransaction struct {
	cursorSource   int
	position       walletTransactionPosition
	Id             string   `json:"id"`
	Source         string   `json:"source"`
	Amount         int64    `json:"amount"`
	Money          *float64 `json:"money,omitempty"`
	TradeNo        string   `json:"trade_no,omitempty"`
	PaymentMethod  string   `json:"payment_method,omitempty"`
	Status         string   `json:"status"`
	CreateTime     int64    `json:"create_time"`
	CompleteTime   int64    `json:"complete_time,omitempty"`
	AdjustmentMode string   `json:"adjustment_mode,omitempty"`
	InvoiceIssued  bool     `json:"invoice_issued,omitempty"`
}

// GetWalletTransactions combines all balance credits and administrator
// adjustments into one reverse-chronological wallet ledger.
func GetWalletTransactions(userId int, pageInfo *common.PageInfo) (transactions []*WalletTransaction, total int64, err error) {
	if pageInfo == nil || pageInfo.GetPage() < 1 || pageInfo.GetPageSize() < 1 {
		return nil, 0, fmt.Errorf("invalid pagination")
	}

	start := pageInfo.GetStartIdx()
	fetchLimit := pageInfo.GetEndIdx()
	if start >= walletTransactionQueryHardLimit {
		fetchLimit = 0
	} else if fetchLimit > walletTransactionQueryHardLimit {
		fetchLimit = walletTransactionQueryHardLimit
	}

	transactions, total, err = queryWalletTransactions(userId, fetchLimit, nil)
	if err != nil {
		return nil, 0, err
	}

	sort.Slice(transactions, func(i, j int) bool {
		if transactions[i].CreateTime == transactions[j].CreateTime {
			return transactions[i].Id > transactions[j].Id
		}
		return transactions[i].CreateTime > transactions[j].CreateTime
	})
	if start >= len(transactions) {
		return []*WalletTransaction{}, total, nil
	}
	end := start + pageInfo.GetPageSize()
	if end > len(transactions) {
		end = len(transactions)
	}
	return transactions[start:end], total, nil
}

// A nil cursor keeps the legacy page-number API's exact totals. Cursor callers
// use indexed lookahead instead, including when the log database is separate.
func queryWalletTransactions(userId, fetchLimit int, cursor *walletTransactionCursor) (transactions []*WalletTransaction, total int64, err error) {
	var (
		topUpCount       int64
		redemptionCount  int64
		adjustmentCount  int64
		affiliateCount   int64
		topUps           []*TopUp
		redemptions      []*Redemption
		adjustments      []*Log
		affiliateRewards []*AffiliateReward
		topUpErr         error
		redemptionErr    error
		adjustmentErr    error
		affiliateErr     error
	)
	adjustmentOrder := "created_at desc, id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		adjustmentOrder = clickHouseLogOrder("")
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		query := DB.Model(&TopUp{}).Where("user_id = ? AND amount > ? AND status = ?", userId, 0, common.TopUpStatusSuccess)
		if cursor == nil {
			topUpErr = query.Count(&topUpCount).Error
		}
		if topUpErr == nil && fetchLimit > 0 {
			topUpErr = cursor.before(query, walletCursorTopUp, "create_time", false).Order("create_time desc, id desc").Limit(fetchLimit).Find(&topUps).Error
		}
	})
	workers.Go(func() {
		redemptionWithoutTopUp := DB.Model(&TopUp{}).Select("1").Where("top_ups.redemption_id = redemptions.id")
		query := DB.Unscoped().Model(&Redemption{}).Where("used_user_id = ? AND status = ?", userId, common.RedemptionCodeStatusUsed).
			Where("NOT EXISTS (?)", redemptionWithoutTopUp)
		if cursor == nil {
			redemptionErr = query.Count(&redemptionCount).Error
		}
		if redemptionErr == nil && fetchLimit > 0 {
			redemptionErr = cursor.before(query, walletCursorRedemption, "redeemed_time", false).Order("redeemed_time desc, id desc").Limit(fetchLimit).Find(&redemptions).Error
		}
	})
	workers.Go(func() {
		query := LOG_DB.Model(&Log{}).Where("user_id = ? AND type = ?", userId, LogTypeWalletAdjustment)
		if cursor == nil {
			adjustmentErr = query.Count(&adjustmentCount).Error
		}
		if adjustmentErr == nil && fetchLimit > 0 {
			adjustmentErr = cursor.before(query, walletCursorAdjustment, "created_at", common.UsingLogDatabase(common.DatabaseTypeClickHouse)).
				Select("id", "created_at", "request_id", "quota", "other").Order(adjustmentOrder).Limit(fetchLimit).Find(&adjustments).Error
		}
	})
	workers.Go(func() {
		query := DB.Model(&AffiliateReward{}).Where("inviter_id = ? AND status = ?", userId, AffiliateRewardGranted)
		if cursor == nil {
			affiliateErr = query.Count(&affiliateCount).Error
		}
		if affiliateErr == nil && fetchLimit > 0 {
			affiliateErr = cursor.before(query, walletCursorAffiliate, "created_at", false).Order("created_at desc, id desc").Limit(fetchLimit).Find(&affiliateRewards).Error
		}
	})
	workers.Wait()
	for _, queryErr := range []error{topUpErr, redemptionErr, adjustmentErr, affiliateErr} {
		if queryErr != nil {
			return nil, 0, queryErr
		}
	}
	total = topUpCount + redemptionCount + adjustmentCount + affiliateCount
	if fetchLimit == 0 {
		return []*WalletTransaction{}, total, nil
	}

	transactions = make([]*WalletTransaction, 0, len(topUps)+len(redemptions)+len(adjustments)+len(affiliateRewards))
	quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
	for _, topUp := range topUps {
		money := topUp.Money
		amount := common.QuotaFromDecimal(decimal.NewFromInt(topUp.Amount).Mul(quotaPerUnit))
		source := WalletTransactionSourceTopUp
		if topUp.PaymentProvider == PaymentProviderRedemption || topUp.PaymentMethod == PaymentMethodRedemption {
			amount = int(topUp.Amount)
			source = WalletTransactionSourceRedemption
		}
		if topUp.PaymentProvider == PaymentProviderStripe || topUp.PaymentMethod == PaymentMethodStripe {
			amount = common.QuotaFromDecimal(decimal.NewFromFloat(topUp.Money).Mul(quotaPerUnit))
		}
		if topUp.PaymentProvider == PaymentProviderCreem || topUp.PaymentMethod == PaymentMethodCreem {
			amount = common.QuotaFromDecimal(decimal.NewFromInt(topUp.Amount))
		}
		paymentMethod := topUp.PaymentMethod
		if paymentMethod == "" {
			paymentMethod = topUp.PaymentProvider
		}
		transactions = append(transactions, &WalletTransaction{
			cursorSource:  walletCursorTopUp,
			position:      walletTransactionPosition{Time: topUp.CreateTime, ID: topUp.Id},
			Id:            fmt.Sprintf("topup-%d", topUp.Id),
			Source:        source,
			Amount:        int64(amount),
			Money:         &money,
			TradeNo:       topUp.TradeNo,
			PaymentMethod: paymentMethod,
			Status:        topUp.Status,
			CreateTime:    topUp.CreateTime,
			CompleteTime:  topUp.CompleteTime,
			InvoiceIssued: topUp.InvoiceIssued,
		})
	}
	for _, redemption := range redemptions {
		transactions = append(transactions, &WalletTransaction{
			cursorSource:  walletCursorRedemption,
			position:      walletTransactionPosition{Time: redemption.RedeemedTime, ID: redemption.Id},
			Id:            fmt.Sprintf("redemption-%d", redemption.Id),
			Source:        WalletTransactionSourceRedemption,
			Amount:        int64(redemption.Quota),
			TradeNo:       fmt.Sprintf("RED-%d", redemption.Id),
			PaymentMethod: WalletTransactionSourceRedemption,
			Status:        common.TopUpStatusSuccess,
			CreateTime:    redemption.RedeemedTime,
			CompleteTime:  redemption.RedeemedTime,
		})
	}
	for _, adjustment := range adjustments {
		adjustmentId := adjustment.RequestId
		if adjustmentId == "" {
			adjustmentId = fmt.Sprintf("%d", adjustment.Id)
		}
		meta := struct {
			WalletAdjustment struct {
				Mode string `json:"mode"`
			} `json:"wallet_adjustment"`
		}{}
		if adjustment.Other != "" {
			_ = common.UnmarshalJsonStr(adjustment.Other, &meta)
		}
		transactions = append(transactions, &WalletTransaction{
			cursorSource:   walletCursorAdjustment,
			position:       walletTransactionPosition{Time: adjustment.CreatedAt, ID: adjustment.Id, RequestID: adjustment.RequestId},
			Id:             "admin-" + adjustmentId,
			Source:         WalletTransactionSourceAdmin,
			Amount:         int64(adjustment.Quota),
			Status:         common.TopUpStatusSuccess,
			CreateTime:     adjustment.CreatedAt,
			CompleteTime:   adjustment.CreatedAt,
			AdjustmentMode: meta.WalletAdjustment.Mode,
		})
	}
	for _, reward := range affiliateRewards {
		transactions = append(transactions, &WalletTransaction{
			cursorSource: walletCursorAffiliate,
			position:     walletTransactionPosition{Time: reward.CreatedAt, ID: reward.Id},
			Id:           fmt.Sprintf("affiliate-%d", reward.Id),
			Source:       WalletTransactionSourceAffiliate,
			Amount:       int64(reward.RewardQuota),
			Status:       common.TopUpStatusSuccess,
			CreateTime:   reward.CreatedAt,
			CompleteTime: reward.CreatedAt,
		})
	}

	return transactions, total, nil
}
