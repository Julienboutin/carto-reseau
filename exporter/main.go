package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	_ "github.com/lib/pq"
)

// ─── Config ──────────────────────────────────────────────────────────────────
type Config struct {
	DBHost     string `json:"db_host"`
	DBPort     string `json:"db_port"`
	DBUser     string `json:"db_user"`
	DBPassword string `json:"db_password"`
	DBName     string `json:"db_name"`
	DBSchema   string `json:"db_schema"`
	OutputDir  string `json:"output_dir"`
}

func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("impossible de lire %s : %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("config invalide : %w", err)
	}
	return &cfg, nil
}

// ─── GeoJSON ─────────────────────────────────────────────────────────────────
type FeatureCollection struct {
	Type     string    `json:"type"`
	Features []Feature `json:"features"`
}
type Feature struct {
	Type       string                 `json:"type"`
	Geometry   json.RawMessage        `json:"geometry"`
	Properties map[string]interface{} `json:"properties"`
}

func nullStr(ns sql.NullString) interface{} {
	if ns.Valid {
		return ns.String
	}
	return nil
}

// ─── Index de recherche ───────────────────────────────────────────────────────
// SearchEntry est la structure sérialisée dans search_index.json
// BBox : [minLng, minLat, maxLng, maxLat]
type SearchEntry struct {
	Type    string     `json:"type"`
	Code    string     `json:"code"`
	Label   string     `json:"label,omitempty"`
	Statut  string     `json:"statut,omitempty"`
	Avct    string     `json:"avct,omitempty"`
	Codeext string     `json:"codeext,omitempty"`
	Comment string     `json:"comment,omitempty"`
	BBox    [4]float64 `json:"bbox"`
}

// buildSearchIndex génère search_index.json depuis la BDD.
// Ce fichier est utilisé par le frontend pour la recherche globale (hors vue).
func buildSearchIndex(db *sql.DB, cfg *Config, outPath string) error {
	log.Println("📇 Construction du search_index.json...")
	var entries []SearchEntry

	// ── Cheminements ──
	rows, err := db.Query(fmt.Sprintf(`
		SELECT
			COALESCE(cm_code,''), COALESCE(cm_statut,''), COALESCE(cm_avct,''),
			COALESCE(cm_codeext,''), COALESCE(cm_comment,''),
			ST_XMin(ST_Transform(ST_Envelope(geom),4326)),
			ST_YMin(ST_Transform(ST_Envelope(geom),4326)),
			ST_XMax(ST_Transform(ST_Envelope(geom),4326)),
			ST_YMax(ST_Transform(ST_Envelope(geom),4326))
		FROM %s.t_cheminement WHERE geom IS NOT NULL`, cfg.DBSchema))
	if err != nil {
		log.Printf("⚠️  search_index cheminements : %v", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var e SearchEntry
			rows.Scan(&e.Code, &e.Statut, &e.Avct, &e.Codeext, &e.Comment,
				&e.BBox[0], &e.BBox[1], &e.BBox[2], &e.BBox[3])
			e.Type = "cheminement"
			entries = append(entries, e)
		}
	}

	// ── PTech ──
	rows2, err := db.Query(fmt.Sprintf(`
		SELECT
			COALESCE(p.pt_code,''), COALESCE(p.pt_etiquet,''),
			ST_X(ST_Transform(n.geom,4326)), ST_Y(ST_Transform(n.geom,4326))
		FROM %s.t_ptech p
		JOIN %s.t_noeud n ON p.pt_nd_code = n.nd_code
		WHERE n.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema))
	if err != nil {
		log.Printf("⚠️  search_index ptech : %v", err)
	} else {
		defer rows2.Close()
		for rows2.Next() {
			var e SearchEntry
			var lng, lat float64
			rows2.Scan(&e.Code, &e.Label, &lng, &lat)
			e.Type = "ptech"
			e.BBox = [4]float64{lng, lat, lng, lat}
			entries = append(entries, e)
		}
	}

	// ── Boîtes ──
	rows3, err := db.Query(fmt.Sprintf(`
		SELECT
			COALESCE(b.bp_code,''), COALESCE(b.bp_etiquet,''), COALESCE(b.bp_statut,''),
			ST_X(ST_Transform(n.geom,4326)), ST_Y(ST_Transform(n.geom,4326))
		FROM %s.t_ebp b
		JOIN %s.t_ptech p ON b.bp_pt_code = p.pt_code
		JOIN %s.t_noeud n ON p.pt_nd_code = n.nd_code
		WHERE n.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema, cfg.DBSchema))
	if err != nil {
		log.Printf("⚠️  search_index boites : %v", err)
	} else {
		defer rows3.Close()
		for rows3.Next() {
			var e SearchEntry
			var lng, lat float64
			rows3.Scan(&e.Code, &e.Label, &e.Statut, &lng, &lat)
			e.Type = "boite"
			e.BBox = [4]float64{lng, lat, lng, lat}
			entries = append(entries, e)
		}
	}

	// ── Câbles ──
	rows4, err := db.Query(fmt.Sprintf(`
		SELECT
			COALESCE(c.cb_code,''), COALESCE(c.cb_etiquet,''), COALESCE(c.cb_avct,''),
			ST_XMin(ST_Transform(ST_Envelope(cl.geom),4326)),
			ST_YMin(ST_Transform(ST_Envelope(cl.geom),4326)),
			ST_XMax(ST_Transform(ST_Envelope(cl.geom),4326)),
			ST_YMax(ST_Transform(ST_Envelope(cl.geom),4326))
		FROM %s.t_cable c
		JOIN %s.t_cableline cl ON cl.cl_cb_code = c.cb_code
		WHERE cl.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema))
	if err != nil {
		log.Printf("⚠️  search_index cables : %v", err)
	} else {
		defer rows4.Close()
		for rows4.Next() {
			var e SearchEntry
			rows4.Scan(&e.Code, &e.Label, &e.Avct,
				&e.BBox[0], &e.BBox[1], &e.BBox[2], &e.BBox[3])
			e.Type = "cable"
			entries = append(entries, e)
		}
	}

	// ── SUF ──
	rows5, err := db.Query(fmt.Sprintf(`
		SELECT
			COALESCE(s.st_code,''),
			ST_X(ST_Transform(n.geom,4326)), ST_Y(ST_Transform(n.geom,4326))
		FROM %s.t_site s
		JOIN %s.t_noeud n ON s.st_nd_code = n.nd_code
		WHERE s.st_typelog = 'CLIENT' AND n.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema))
	if err != nil {
		log.Printf("⚠️  search_index suf : %v", err)
	} else {
		defer rows5.Close()
		for rows5.Next() {
			var e SearchEntry
			var lng, lat float64
			rows5.Scan(&e.Code, &lng, &lat)
			e.Type = "suf"
			e.BBox = [4]float64{lng, lat, lng, lat}
			entries = append(entries, e)
		}
	}

	// ── Sites techniques ──
	rows6, err := db.Query(fmt.Sprintf(`
		SELECT
			COALESCE(s.st_code,''), COALESCE(l.lc_codeext,''),
			ST_X(ST_Transform(n.geom,4326)), ST_Y(ST_Transform(n.geom,4326))
		FROM %s.t_site s
		JOIN %s.t_noeud n ON s.st_nd_code = n.nd_code
		LEFT JOIN %s.t_local l ON l.lc_st_code = s.st_code
		WHERE s.st_typelog = 'RESEAU' AND n.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema, cfg.DBSchema))
	if err != nil {
		log.Printf("⚠️  search_index sitetech : %v", err)
	} else {
		defer rows6.Close()
		for rows6.Next() {
			var e SearchEntry
			var lng, lat float64
			rows6.Scan(&e.Code, &e.Label, &lng, &lat)
			e.Type = "sitetech"
			e.BBox = [4]float64{lng, lat, lng, lat}
			entries = append(entries, e)
		}
	}

	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "")
	if err := enc.Encode(entries); err != nil {
		return err
	}
	log.Printf("✅ search_index.json généré : %d entrées", len(entries))
	return nil
}

// ─── Exports BDD -> GeoJSON ──────────────────────────────────────────────────
func exportGeoJSON(db *sql.DB, cfg *Config, outPath string) (int, error) {
	log.Println("📡 Export cheminements...")
	query := fmt.Sprintf(`
		SELECT cm_code, cm_perirec, cm_ndcode1, cm_ndcode2, cm_compo, cm_statut,
		       cm_avct, cm_typelog, cm_typ_imp, cm_prop, cm_gest, cm_codeext, cm_comment,
		       ST_AsGeoJSON(ST_Transform(geom, 4326))
		FROM %s.t_cheminement WHERE geom IS NOT NULL`, cfg.DBSchema)
	rows, err := db.Query(query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	fc := &FeatureCollection{Type: "FeatureCollection"}
	for rows.Next() {
		var cmCode, cmPerirec, cmNdcode1, cmNdcode2, cmCompo, cmStatut, cmAvct,
			cmTypelog, cmTypImp, cmProp, cmGest, cmCodeext, cmComment sql.NullString
		var geomJSON string
		if err := rows.Scan(&cmCode, &cmPerirec, &cmNdcode1, &cmNdcode2, &cmCompo,
			&cmStatut, &cmAvct, &cmTypelog, &cmTypImp, &cmProp, &cmGest, &cmCodeext,
			&cmComment, &geomJSON); err == nil {
			fc.Features = append(fc.Features, Feature{
				Type:     "Feature",
				Geometry: json.RawMessage(geomJSON),
				Properties: map[string]interface{}{
					"cm_code":    nullStr(cmCode),
					"cm_statut":  nullStr(cmStatut),
					"cm_avct":    nullStr(cmAvct),
					"cm_prop":    nullStr(cmProp),
					"cm_gest":    nullStr(cmGest),
					"cm_codeext": nullStr(cmCodeext),
					"cm_comment": nullStr(cmComment),
					"cm_ndcode1": nullStr(cmNdcode1),
					"cm_ndcode2": nullStr(cmNdcode2),
					"cm_compo":   nullStr(cmCompo),
					"cm_typelog": nullStr(cmTypelog),
					"cm_typ_imp": nullStr(cmTypImp),
					"cm_perirec": nullStr(cmPerirec),
				},
			})
		}
	}
	f, _ := os.Create(outPath)
	defer f.Close()
	json.NewEncoder(f).Encode(fc)
	return len(fc.Features), nil
}

func exportPointsTechWithFC(db *sql.DB, cfg *Config, outPath string) (int, error) {
	log.Println("📡 Export ptech...")
	query := fmt.Sprintf(`
		SELECT p.pt_code, p.pt_etiquet, p.pt_typephy,
		       ST_AsGeoJSON(ST_Transform(n.geom, 4326))
		FROM %s.t_ptech p
		JOIN %s.t_noeud n ON p.pt_nd_code = n.nd_code
		WHERE n.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema)
	rows, err := db.Query(query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	fc := &FeatureCollection{Type: "FeatureCollection"}
	for rows.Next() {
		var ptCode, ptEtiquet, ptTypephy sql.NullString
		var geom string
		if err := rows.Scan(&ptCode, &ptEtiquet, &ptTypephy, &geom); err == nil {
			fc.Features = append(fc.Features, Feature{
				Type:     "Feature",
				Geometry: json.RawMessage(geom),
				Properties: map[string]interface{}{
					"pt_code":    nullStr(ptCode),
					"pt_etiquet": nullStr(ptEtiquet),
					"pt_typephy": nullStr(ptTypephy),
				},
			})
		}
	}
	f, _ := os.Create(outPath)
	defer f.Close()
	json.NewEncoder(f).Encode(fc)
	return len(fc.Features), nil
}

func exportBoites(db *sql.DB, cfg *Config, outPath string) (int, error) {
	log.Println("📡 Export boîtes...")
	query := fmt.Sprintf(`
		SELECT b.bp_code, b.bp_etiquet, b.bp_statut,
		       ST_AsGeoJSON(ST_Transform(n.geom, 4326))
		FROM %s.t_ebp b
		JOIN %s.t_ptech p ON b.bp_pt_code = p.pt_code
		JOIN %s.t_noeud n ON p.pt_nd_code = n.nd_code
		WHERE n.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema, cfg.DBSchema)
	rows, err := db.Query(query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	fc := &FeatureCollection{Type: "FeatureCollection"}
	for rows.Next() {
		var bpCode, bpEtiquet, bpStatut sql.NullString
		var geom string
		if err := rows.Scan(&bpCode, &bpEtiquet, &bpStatut, &geom); err == nil {
			fc.Features = append(fc.Features, Feature{
				Type:     "Feature",
				Geometry: json.RawMessage(geom),
				Properties: map[string]interface{}{
					"bp_code":    nullStr(bpCode),
					"bp_etiquet": nullStr(bpEtiquet),
					"bp_statut":  nullStr(bpStatut),
				},
			})
		}
	}
	f, _ := os.Create(outPath)
	defer f.Close()
	json.NewEncoder(f).Encode(fc)
	return len(fc.Features), nil
}

func exportCables(db *sql.DB, cfg *Config, outPath string) (int, error) {
	log.Println("📡 Export câbles...")
	query := fmt.Sprintf(`
		SELECT cl.cl_cb_code, c.cb_etiquet, c.cb_capafo, c.cb_avct,
		       ST_AsGeoJSON(ST_Transform(cl.geom, 4326))
		FROM %s.t_cableline cl
		JOIN %s.t_cable c ON cl.cl_cb_code = c.cb_code
		WHERE cl.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema)
	rows, err := db.Query(query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	fc := &FeatureCollection{Type: "FeatureCollection"}
	for rows.Next() {
		var clCbCode, cbEtiquet, cbCapafo, cbAvct sql.NullString
		var geom string
		if err := rows.Scan(&clCbCode, &cbEtiquet, &cbCapafo, &cbAvct, &geom); err == nil {
			fc.Features = append(fc.Features, Feature{
				Type:     "Feature",
				Geometry: json.RawMessage(geom),
				Properties: map[string]interface{}{
					"cl_cb_code": nullStr(clCbCode),
					"cb_etiquet": nullStr(cbEtiquet),
					"cb_capafo":  nullStr(cbCapafo),
					"cb_avct":    nullStr(cbAvct),
				},
			})
		}
	}
	f, _ := os.Create(outPath)
	defer f.Close()
	json.NewEncoder(f).Encode(fc)
	return len(fc.Features), nil
}

func exportSUF(db *sql.DB, cfg *Config, outPath string) (int, error) {
	log.Println("📡 Export SUF...")
	query := fmt.Sprintf(`
		SELECT s.st_code, s.st_nd_code, s.st_typelog,
		       ST_AsGeoJSON(ST_Transform(n.geom, 4326))
		FROM %s.t_site s
		JOIN %s.t_noeud n ON s.st_nd_code = n.nd_code
		WHERE s.st_typelog = 'CLIENT' AND n.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema)
	rows, err := db.Query(query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	fc := &FeatureCollection{Type: "FeatureCollection"}
	for rows.Next() {
		var stCode, stNdCode, stTypelog sql.NullString
		var geom string
		if err := rows.Scan(&stCode, &stNdCode, &stTypelog, &geom); err == nil {
			fc.Features = append(fc.Features, Feature{
				Type:     "Feature",
				Geometry: json.RawMessage(geom),
				Properties: map[string]interface{}{
					"st_code":    nullStr(stCode),
					"st_nd_code": nullStr(stNdCode),
					"st_typelog": nullStr(stTypelog),
				},
			})
		}
	}
	f, _ := os.Create(outPath)
	defer f.Close()
	json.NewEncoder(f).Encode(fc)
	return len(fc.Features), nil
}

func exportSitesTech(db *sql.DB, cfg *Config, outPath string) (int, error) {
	log.Println("📡 Export sites techniques...")
	query := fmt.Sprintf(`
		SELECT s.st_code, s.st_nd_code, s.st_typelog, l.lc_codeext,
		       ST_AsGeoJSON(ST_Transform(n.geom, 4326))
		FROM %s.t_site s
		JOIN %s.t_noeud n ON s.st_nd_code = n.nd_code
		LEFT JOIN %s.t_local l ON l.lc_st_code = s.st_code
		WHERE s.st_typelog = 'RESEAU' AND n.geom IS NOT NULL`, cfg.DBSchema, cfg.DBSchema, cfg.DBSchema)
	rows, err := db.Query(query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	fc := &FeatureCollection{Type: "FeatureCollection"}
	for rows.Next() {
		var stCode, stNdCode, stTypelog, lcCodeext sql.NullString
		var geom string
		if err := rows.Scan(&stCode, &stNdCode, &stTypelog, &lcCodeext, &geom); err == nil {
			fc.Features = append(fc.Features, Feature{
				Type:     "Feature",
				Geometry: json.RawMessage(geom),
				Properties: map[string]interface{}{
					"st_code":    nullStr(stCode),
					"st_nd_code": nullStr(stNdCode),
					"st_typelog": nullStr(stTypelog),
					"lc_codeext": nullStr(lcCodeext),
				},
			})
		}
	}
	f, _ := os.Create(outPath)
	defer f.Close()
	json.NewEncoder(f).Encode(fc)
	return len(fc.Features), nil
}

// ─── Tippecanoe ──────────────────────────────────────────────────────────────

// Lignes : --coalesce-densest-as-needed pour ne JAMAIS supprimer de features.
// On commence à Z10 (inutile d'avoir des cheminements à Z8 où on ne voit rien).
func runTippecanoe_Lines(geojsonPath, mbtilesPath, layerName string) error {
	log.Printf("🔧 Tippecanoe LIGNES : %s...", layerName)
	cmd := exec.Command("tippecanoe",
		"-o", mbtilesPath,
		"-l", layerName,
		"-Z", "10", // zoom min : inutile d'avoir des lignes à Z8
		"-z", "16", // zoom max
		"--no-feature-limit",   // ne jamais supprimer de features
		"--no-tile-size-limit", // pas de limite de taille de tuile
		"--simplification=2",   // simplification légère aux zooms bas
		"--simplify-only-low-zooms",
		"--coalesce-densest-as-needed", // fusionne plutôt que supprimer
		"--force",
		geojsonPath,
	)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// Points : minzoom 12 — inutile d'afficher des milliers de points à Z8.
// -r1 = pas de clustering, --no-tile-size-limit = on garde tout.
func runTippecanoe_Points(geojsonPath, mbtilesPath, layerName string) error {
	log.Printf("🔧 Tippecanoe POINTS : %s...", layerName)
	cmd := exec.Command("tippecanoe",
		"-o", mbtilesPath,
		"-l", layerName,
		"-Z", "12", // zoom min : les points n'ont pas de sens avant z12
		"-z", "16",
		"-r1", // pas de clustering automatique
		"--no-tile-size-limit",
		"--no-feature-limit",
		"--force",
		geojsonPath,
	)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// tile-join crée un fichier .mbtiles fusionné depuis plusieurs .mbtiles.
func runTileJoin_File(outputMbtiles string, inputMbtiles ...string) error {
	log.Println("🔗 Fusion finale dans le fichier maître MBTiles...")
	args := append([]string{"-o", outputMbtiles, "--force"}, inputMbtiles...)
	cmd := exec.Command("tile-join", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// ─── Job parallèle ───────────────────────────────────────────────────────────
type exportJob struct {
	name     string
	geoPath  string
	mbPath   string
	isLine   bool
	exportFn func(*sql.DB, *Config, string) (int, error)
}

// ─── Main ────────────────────────────────────────────────────────────────────
func main() {
	start := time.Now()

	configPath := "config.json"
	if len(os.Args) > 1 {
		configPath = os.Args[1]
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		log.Fatalf("❌ %v", err)
	}

	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		cfg.DBHost, cfg.DBPort, cfg.DBUser, cfg.DBPassword, cfg.DBName)
	db, err := sql.Open("postgres", dsn)
	if err != nil || db.Ping() != nil {
		log.Fatalf("❌ PostgreSQL injoignable : %v", err)
	}

	// Pool de connexions BDD : on va lancer plusieurs requêtes en parallèle
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	defer db.Close()

	outDir := cfg.OutputDir
	if outDir == "" {
		outDir = "./data"
	}
	os.MkdirAll(outDir, 0755)

	timestamp := time.Now().Format("20060102_150405")

	// ── 1. Index de recherche (lancé en parallèle des exports GeoJSON) ──
	searchIndexPath := filepath.Join(outDir, "search_index.json")
	var wgIndex sync.WaitGroup
	wgIndex.Add(1)
	go func() {
		defer wgIndex.Done()
		if err := buildSearchIndex(db, cfg, searchIndexPath); err != nil {
			log.Printf("⚠️  search_index : %v", err)
		}
	}()

	// ── 2. Définition des jobs d'export ──
	jobs := []exportJob{
		{
			name:     "cheminement",
			geoPath:  filepath.Join(outDir, fmt.Sprintf("cheminement_%s.geojson", timestamp)),
			mbPath:   filepath.Join(outDir, "cheminement.mbtiles"),
			isLine:   true,
			exportFn: exportGeoJSON,
		},
		{
			name:     "ptech",
			geoPath:  filepath.Join(outDir, fmt.Sprintf("ptech_%s.geojson", timestamp)),
			mbPath:   filepath.Join(outDir, "ptech.mbtiles"),
			isLine:   false,
			exportFn: exportPointsTechWithFC,
		},
		{
			name:     "boite",
			geoPath:  filepath.Join(outDir, fmt.Sprintf("ebp_%s.geojson", timestamp)),
			mbPath:   filepath.Join(outDir, "boite.mbtiles"),
			isLine:   false,
			exportFn: exportBoites,
		},
		{
			name:     "cable",
			geoPath:  filepath.Join(outDir, fmt.Sprintf("cable_%s.geojson", timestamp)),
			mbPath:   filepath.Join(outDir, "cable.mbtiles"),
			isLine:   true,
			exportFn: exportCables,
		},
		{
			name:     "suf",
			geoPath:  filepath.Join(outDir, fmt.Sprintf("suf_%s.geojson", timestamp)),
			mbPath:   filepath.Join(outDir, "suf.mbtiles"),
			isLine:   false,
			exportFn: exportSUF,
		},
		{
			name:     "sitetech",
			geoPath:  filepath.Join(outDir, fmt.Sprintf("sitetech_%s.geojson", timestamp)),
			mbPath:   filepath.Join(outDir, "sitetech.mbtiles"),
			isLine:   false,
			exportFn: exportSitesTech,
		},
	}

	// ── 3. Exécution parallèle avec semaphore (max 3 en parallèle = CPU-bound) ──
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3) // max 3 exports simultanés
	var mu sync.Mutex
	var mbtilesFiles []string

	for _, job := range jobs {
		wg.Add(1)
		go func(j exportJob) {
			defer wg.Done()

			// Acquérir le semaphore
			sem <- struct{}{}
			defer func() { <-sem }()

			count, err := j.exportFn(db, cfg, j.geoPath)
			if err != nil {
				log.Printf("❌ Export %s : %v", j.name, err)
				return
			}
			if count == 0 {
				log.Printf("⚠️  %s : aucune donnée, saut", j.name)
				return
			}
			log.Printf("✅ %s : %d features exportées", j.name, count)

			// Tippecanoe (bloquant, CPU-bound — le semaphore limite la concurrence)
			var tipErr error
			if j.isLine {
				tipErr = runTippecanoe_Lines(j.geoPath, j.mbPath, j.name)
			} else {
				tipErr = runTippecanoe_Points(j.geoPath, j.mbPath, j.name)
			}
			if tipErr != nil {
				log.Printf("❌ Tippecanoe %s : %v", j.name, tipErr)
				return
			}

			mu.Lock()
			mbtilesFiles = append(mbtilesFiles, j.mbPath)
			mu.Unlock()
		}(job)
	}

	// Attendre tous les exports + tippecanoe
	wg.Wait()

	// Attendre aussi le search_index
	wgIndex.Wait()

	// ── 4. Fusion tile-join ──
	masterMbtilesPath := filepath.Join(outDir, "geogthd3_master.mbtiles")
	if len(mbtilesFiles) == 0 {
		log.Println("⚠️  Aucune donnée extraite — fichier master non créé.")
		return
	}

	if err := runTileJoin_File(masterMbtilesPath, mbtilesFiles...); err != nil {
		log.Fatalf("❌ Erreur tile-join : %v", err)
	}

	elapsed := time.Since(start).Round(time.Second)
	log.Printf("🎉 TERMINÉ en %s ! Master : %s | Index : %s", elapsed, masterMbtilesPath, searchIndexPath)
}
