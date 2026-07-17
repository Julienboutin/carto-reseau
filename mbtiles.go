package main

import (
	"database/sql"
	"fmt"
	"log"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

type MBTilesDB struct {
	db        *sql.DB
	name      string
	dedupMode bool
}

func openMBTiles(path string) (*MBTilesDB, error) {
	db, err := sql.Open("sqlite", path+"?mode=ro&cache=shared")
	if err != nil {
		return nil, err
	}

	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("impossible de lire le schéma : %w", err)
	}
	tables := make(map[string]bool)
	for rows.Next() {
		var t string
		rows.Scan(&t)
		tables[t] = true
	}
	rows.Close()

	if !tables["tiles"] && !tables["map"] {
		db.Close()
		return nil, fmt.Errorf("pas un MBTiles valide (tables trouvées: %v)", tables)
	}

	// Tippecanoe utilise map+images (déduplication), d'autres outils utilisent tiles direct
	dedupMode := tables["map"] && tables["images"]
	name := strings.TrimSuffix(filepath.Base(path), ".mbtiles")
	log.Printf("✅ MBTiles ouvert : %s (dedup=%v)", path, dedupMode)
	return &MBTilesDB{db: db, name: name, dedupMode: dedupMode}, nil
}

// getBounds lit la valeur "bounds" dans la table metadata du MBTiles.
// Format attendu : "minLng,minLat,maxLng,maxLat" (standard MBTiles / Tippecanoe).
func (m *MBTilesDB) getBounds() (minLng, minLat, maxLng, maxLat float64, err error) {
	var val string
	err = m.db.QueryRow(`SELECT value FROM metadata WHERE name='bounds'`).Scan(&val)
	if err != nil {
		return
	}
	_, err = fmt.Sscanf(val, "%f,%f,%f,%f", &minLng, &minLat, &maxLng, &maxLat)
	return
}

func (m *MBTilesDB) getTile(z, x, y int) ([]byte, error) {
	yTMS := (1 << z) - 1 - y
	var data []byte
	var err error

	if m.dedupMode {
		err = m.db.QueryRow(`
			SELECT images.tile_data
			FROM map
			JOIN images ON map.tile_id = images.tile_id
			WHERE map.zoom_level=? AND map.tile_column=? AND map.tile_row=?
		`, z, x, yTMS).Scan(&data)
	} else {
		err = m.db.QueryRow(
			`SELECT tile_data FROM tiles WHERE zoom_level=? AND tile_column=? AND tile_row=?`,
			z, x, yTMS,
		).Scan(&data)
	}
	return data, err
}
