package server

import (
	"reflect"
	"time"

	"gorm.io/gorm"
)

func registerRequestRollupInvalidation(db *gorm.DB) error {
	return db.Callback().Create().After("gorm:create").Before("gorm:commit_or_rollback_transaction").Register("tokenhub:invalidate_request_rollups", func(tx *gorm.DB) {
		if tx.Error != nil || tx.Statement.Schema == nil || tx.Statement.Schema.Table != "request_logs" {
			return
		}
		field := tx.Statement.Schema.LookUpField("CreatedAt")
		if field == nil {
			return
		}
		value := tx.Statement.ReflectValue
		values := []reflect.Value{value}
		if value.Kind() == reflect.Slice || value.Kind() == reflect.Array {
			values = make([]reflect.Value, value.Len())
			for i := range values {
				values[i] = value.Index(i)
			}
		}
		for _, value := range values {
			created, _ := field.ValueOf(tx.Statement.Context, value)
			at, ok := created.(time.Time)
			if !ok || at.IsZero() {
				continue
			}
			if err := invalidateRequestRollupAt(tx.Session(&gorm.Session{NewDB: true}), at); err != nil {
				_ = tx.AddError(err)
				return
			}
		}
	})
}

func invalidateRequestRollupAt(tx *gorm.DB, at time.Time) error {
	var candidates []usageRollupDay
	if err := tx.Model(&usageRollupDay{}).
		Where("status = ? AND bucket_day >= ? AND bucket_day <= ? AND updated_at >= ?", "ready",
			at.UTC().AddDate(0, 0, -1).Format(bucketDayLayout), at.UTC().AddDate(0, 0, 1).Format(bucketDayLayout), at).
		Find(&candidates).Error; err != nil {
		return err
	}
	for _, day := range candidates {
		loc, err := time.LoadLocation(day.Timezone)
		if err != nil {
			return err
		}
		date := normalizeBucketDay(day.BucketDay)
		start, err := time.ParseInLocation(bucketDayLayout, date, loc)
		if err != nil {
			return err
		}
		from, before, err := rollupDayBounds(start, day.Timezone)
		if err != nil {
			return err
		}
		if !at.Before(from) && at.Before(before) {
			if err := tx.Model(&usageRollupDay{}).Where("bucket_day = ? AND timezone = ? AND status = ?", date, day.Timezone, "ready").Update("status", "pending").Error; err != nil {
				return err
			}
		}
	}
	return nil
}
