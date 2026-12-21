package repository

import (
	"log"
	"os"
	"time"

	"ai-eino-interview-agent/internal/config"
	"ai-eino-interview-agent/internal/model"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// DB 全局数据库实例
var DB *gorm.DB

// InitDatabase 初始化数据库连接
func InitDatabase(dbConfig config.DatabaseConfig) error {
	// 配置GORM日志
	sqlLogger := logger.New(
		log.New(os.Stdout, "\r\n", log.LstdFlags),
		logger.Config{
			SlowThreshold:             200 * time.Millisecond,
			LogLevel:                  logger.Warn,
			IgnoreRecordNotFoundError: true,
			Colorful:                  false,
			ParameterizedQueries:      true,
		},
	)

	// 连接数据库
	db, err := gorm.Open(mysql.Open(dbConfig.DSN), &gorm.Config{
		Logger: sqlLogger,
	})
	if err != nil {
		return err
	}

	// 配置连接池
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}

	sqlDB.SetMaxIdleConns(dbConfig.MaxIdleConns)
	sqlDB.SetMaxOpenConns(dbConfig.MaxOpenConns)
	if dbConfig.ConnMaxLifetime != "" {
		connMaxLifetime, err := time.ParseDuration(dbConfig.ConnMaxLifetime)
		if err == nil {
			sqlDB.SetConnMaxLifetime(connMaxLifetime)
		}
	}

	// 设置全局DB实例
	DB = db

	// 设置 model 包的 DB 获取函数
	model.SetDBGetter(GetDB)

	// 自动迁移数据库表结构
	err = migrateDatabase()
	if err != nil {
		return err
	}

	log.Println("数据库连接成功并完成迁移")
	return nil
}

// migrateDatabase 执行数据库迁移
func migrateDatabase() error {
	return DB.AutoMigrate(
		&model.User{},
		&model.UserModel{},
		&model.InterviewRecord{},
		&model.InterviewDialogue{},
		&model.InterviewEvaluation{},
		&model.AnswerReport{},
		&model.Resume{},
		&model.PredictionRecord{},
		&model.PredictionQuestion{},
	)
}

// GetDB 获取数据库实例
func GetDB() *gorm.DB {
	return DB
}
