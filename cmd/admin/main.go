package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"runjie-sofa-interface/internal/config"
	"runjie-sofa-interface/internal/store"
	"time"
)

func main() {
	id := flag.String("user", "", "internal user ID shown on the My page")
	role := flag.String("role", "admin", "admin or customer")
	flag.Parse()
	if *id == "" || (*role != "admin" && *role != "customer") {
		log.Fatal("usage: admin -user u_xxx -role admin|customer")
	}
	if e := config.LoadDotEnv(".env"); e != nil {
		log.Fatal(e)
	}
	if config.DatabaseConnection() == "" {
		log.Fatal("DATABASE_URL is required; for memory development use DEV_ADMIN_OPENIDS")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, e := store.OpenPostgres(ctx, config.DatabaseConnection())
	if e != nil {
		log.Fatal("database connection failed")
	}
	defer r.Close()
	if e = r.SetRole(ctx, *id, *role); e != nil {
		log.Fatal(e)
	}
	fmt.Printf("User %s role updated to %s\n", *id, *role)
}
