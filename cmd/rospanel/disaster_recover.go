package main

import (
	"fmt"
	"log"
	"strings"

	"github.com/Shu1t3/rospanel-shu1t3/internal/backup"
)

// runDisasterRecover restores a master in one command from a local or remote backup.
func runDisasterRecover(dataDir string, args []string) {
	var fromFile, passphrase string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--from" && i+1 < len(args):
			fromFile = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--from="):
			fromFile = strings.TrimPrefix(args[i], "--from=")
		case args[i] == "--passphrase" && i+1 < len(args):
			passphrase = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--passphrase="):
			passphrase = strings.TrimPrefix(args[i], "--passphrase=")
		}
	}

	if fromFile == "" {
		log.Fatal("disaster-recover: --from <backup.tar.gz> required")
	}

	report, err := backup.DisasterRecoverFromBackup(fromFile, dataDir, passphrase)
	if err != nil {
		log.Fatalf("disaster recovery failed: %v", err)
	}

	fmt.Printf("\n=== AВАРИЙНОЕ ВОССТАНОВЛЕНИЕ (DISASTER RECOVERY) ===\n")
	fmt.Printf("Публичный домен:     %s\n", report.PublicDomain)
	fmt.Printf("Секретный путь:      /%s/\n", report.SecretPath)
	fmt.Printf("Пользователей:       %d\n", report.UsersCount)
	fmt.Printf("Дата снимка:         %s\n", report.BackupCreatedAt)
	fmt.Printf("Оценка потерь (RPO): %s\n", report.EstimatedDataLoss)
	fmt.Printf("Снимок развернут в staging. Перезапустите службу: systemctl restart rospanel\n\n")
}
