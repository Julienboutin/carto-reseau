package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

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
		return nil, err
	}
	var cfg Config
	return &cfg, json.Unmarshal(data, &cfg)
}

// ─── Cache LRU ───────────────────────────────────────────────────────────────
// Cache LRU simple sans dépendance externe.
// Stocke les tuiles chaudes en mémoire pour éviter les lectures SQLite répétées.
// Taille : 2048 entrées (~200 Mo selon la taille des tuiles gzip).

type lruEntry struct {
	key  string
	data []byte
	prev *lruEntry
	next *lruEntry
}

type TileCache struct {
	mu      sync.Mutex
	cap     int
	entries map[string]*lruEntry
	head    *lruEntry // most recent
	tail    *lruEntry // least recent
}

func newTileCache(capacity int) *TileCache {
	head := &lruEntry{}
	tail := &lruEntry{}
	head.next = tail
	tail.prev = head
	return &TileCache{
		cap:     capacity,
		entries: make(map[string]*lruEntry, capacity),
		head:    head,
		tail:    tail,
	}
}

func (c *TileCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok {
		c.moveToFront(e)
		return e.data, true
	}
	return nil, false
}

func (c *TileCache) set(key string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok {
		e.data = data
		c.moveToFront(e)
		return
	}
	e := &lruEntry{key: key, data: data}
	c.entries[key] = e
	c.addFront(e)
	if len(c.entries) > c.cap {
		c.evict()
	}
}

func (c *TileCache) moveToFront(e *lruEntry) {
	e.prev.next = e.next
	e.next.prev = e.prev
	c.addFront(e)
}

func (c *TileCache) addFront(e *lruEntry) {
	e.prev = c.head
	e.next = c.head.next
	c.head.next.prev = e
	c.head.next = e
}

func (c *TileCache) evict() {
	lru := c.tail.prev
	lru.prev.next = c.tail
	c.tail.prev = lru.prev
	delete(c.entries, lru.key)
}

// ─── Serveur ──────────────────────────────────────────────────────────────────
type Server struct {
	fond       *MBTilesDB
	masterData *MBTilesDB
	cache      *TileCache
	staticDir  string
	hasFond    bool
	pdbDB      *sql.DB // plans de boîte SQLite
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir(s.staticDir))))
	mux.HandleFunc("/data/pdb/", s.handlePlan)

	// Tuiles
	mux.HandleFunc("/tiles/fond/", s.handleTileFond)
	mux.HandleFunc("/tiles/master/", s.handleTileMaster)

	// API
	mux.HandleFunc("/api/bounds", s.handleBounds)
	mux.HandleFunc("/api/search", s.handleSearch)
	mux.HandleFunc("/api/config", s.handleConfig) // ← nouveau : indique au frontend si le fond local est dispo

	return corsMiddleware(mux)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	http.ServeFile(w, r, filepath.Join(s.staticDir, "index.html"))
}

// handlePlan sert le HTML d'une boîte depuis pdb.db
// URL : /data/pdb/{CODE_BOITE}
func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	if s.pdbDB == nil {
		http.Error(w, "pdb.db non disponible", http.StatusServiceUnavailable)
		return
	}
	code := strings.TrimPrefix(r.URL.Path, "/data/pdb/")
	code = strings.TrimSuffix(code, ".html")
	code = strings.TrimSpace(code)
	if code == "" {
		http.NotFound(w, r)
		return
	}
	var htmlContent string
	err := s.pdbDB.QueryRowContext(r.Context(),
		"SELECT html FROM plans WHERE code = ?", code).Scan(&htmlContent)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "erreur lecture plan", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "max-age=3600")
	fmt.Fprint(w, htmlContent)
}

// parseTileURL extrait z/x/y depuis un path comme /tiles/master/12/1234/5678
func parseTileURL(path string) (z, x, y int, err error) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 5 {
		return 0, 0, 0, fmt.Errorf("url invalide : %s", path)
	}
	z, err = strconv.Atoi(parts[2])
	if err != nil {
		return
	}
	x, err = strconv.Atoi(parts[3])
	if err != nil {
		return
	}
	y, err = strconv.Atoi(parts[4])
	return
}

func writeTile(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", "application/x-protobuf")
	// Cache navigateur 7 jours — les tuiles ne changent qu'après un re-export
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	if len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b {
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Write(data)
}

func (s *Server) serveTile(w http.ResponseWriter, r *http.Request, db *MBTilesDB, cachePrefix string) {
	z, x, y, err := parseTileURL(r.URL.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Clé cache : préfixe + z/x/y pour éviter les collisions entre fond et master
	cacheKey := fmt.Sprintf("%s:%d/%d/%d", cachePrefix, z, x, y)

	// Essai cache mémoire
	if data, ok := s.cache.get(cacheKey); ok {
		writeTile(w, data)
		return
	}

	// Lecture SQLite
	data, err := db.getTile(z, x, y)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "erreur serveur", 500)
		return
	}

	// Mise en cache avant envoi
	s.cache.set(cacheKey, data)
	writeTile(w, data)
}

func (s *Server) handleTileFond(w http.ResponseWriter, r *http.Request) {
	if s.fond == nil {
		http.NotFound(w, r)
		return
	}
	s.serveTile(w, r, s.fond, "fond")
}

func (s *Server) handleTileMaster(w http.ResponseWriter, r *http.Request) {
	if s.masterData == nil {
		http.NotFound(w, r)
		return
	}
	s.serveTile(w, r, s.masterData, "master")
}

func (s *Server) handleBounds(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.masterData == nil {
		http.Error(w, `{"error":"no data"}`, 404)
		return
	}
	minLng, minLat, maxLng, maxLat, err := s.masterData.getBounds()
	if err != nil {
		http.Error(w, `{"error":"bounds not found"}`, 404)
		return
	}
	json.NewEncoder(w).Encode(map[string]float64{
		"minLng": minLng, "minLat": minLat,
		"maxLng": maxLng, "maxLat": maxLat,
	})
}

// handleSearch sert le fichier search_index.json s'il existe.
// Sinon retourne un hint pour que le frontend sache qu'il doit filtrer côté client.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	// On cherche d'abord dans data/, puis dans static/../data/
	candidates := []string{
		filepath.Join(s.staticDir, "..", "data", "search_index.json"),
		filepath.Join(".", "data", "search_index.json"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			// Cache 1h pour le search_index (se régénère à chaque export)
			w.Header().Set("Cache-Control", "public, max-age=3600")
			http.ServeFile(w, r, p)
			return
		}
	}
	json.NewEncoder(w).Encode(map[string]string{"hint": "filter_client_side"})
}

// handleConfig expose au frontend la configuration serveur utile :
// - hasFond : indique si le fond de plan local est disponible
// Le frontend adapte alors sa source de tuiles raster.
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"hasFond": s.hasFond,
	})
}

func logStaticIndex(dir string) {
	indexPath := filepath.Join(dir, "index.html")
	absDir, _ := filepath.Abs(dir)
	absIndex, _ := filepath.Abs(indexPath)
	fi, err := os.Stat(indexPath)
	if err != nil {
		log.Printf("📂 static → %s", absDir)
		return
	}
	log.Printf("📂 static → %s", absDir)
	log.Printf("   index.html → %s (%d octets, modifié %s)",
		absIndex, fi.Size(), fi.ModTime().Format("2006-01-02 15:04:05"))
}

// resolveStaticDir localise static/index.html :
// - exe compilé → uniquement <dossier exe>/static (jamais le cache go-build)
// - go run      → uniquement ./static du projet courant
func resolveStaticDir(exePath string) string {
	exePath, _ = filepath.EvalSymlinks(exePath)
	exeDir := filepath.Dir(exePath)
	slashPath := filepath.ToSlash(exePath)

	if strings.Contains(slashPath, "go-build") {
		if _, err := os.Stat(filepath.Join(".", "static", "index.html")); err == nil {
			logStaticIndex("./static")
			return "./static"
		}
	} else if _, err := os.Stat(filepath.Join(exeDir, "static", "index.html")); err == nil {
		dir := filepath.Join(exeDir, "static")
		logStaticIndex(dir)
		return dir
	}

	for _, dir := range []string{"./static", filepath.Join(exeDir, "static")} {
		if _, err := os.Stat(filepath.Join(dir, "index.html")); err == nil {
			logStaticIndex(dir)
			return dir
		}
	}

	log.Println("⚠️  static/index.html introuvable — fallback ./static")
	return "./static"
}

func main() {
	configPath := "config.json"
	if len(os.Args) > 1 {
		configPath = os.Args[1]
	}

	cfg, err := loadConfig(configPath)
	if err != nil {
		cfg = &Config{OutputDir: "./data"}
	}

	dataDir := cfg.OutputDir
	if dataDir == "" {
		dataDir = "./data"
	}

	exe, _ := os.Executable()
	exeDir := filepath.Dir(exe)

	findFile := func(name string) string {
		for _, p := range []string{
			filepath.Join(dataDir, name),
			filepath.Join(exeDir, "data", name),
			filepath.Join(".", "data", name),
		} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		return ""
	}

	srv := &Server{
		staticDir: resolveStaticDir(exe),
		// Cache LRU 2048 tuiles.
		// En pratique ~100-200 Mo RAM selon la densité des tuiles.
		// Augmente si tu as de la RAM disponible (ex: 4096 pour ~400 Mo).
		cache: newTileCache(2048),
	}

	// 1. Fond de plan local (optionnel)
	if p := findFile("fond.mbtiles"); p != "" {
		srv.fond, err = openMBTiles(p)
		if err != nil {
			log.Printf("⚠️  fond.mbtiles : %v", err)
		} else {
			srv.hasFond = true
			log.Printf("✅ Fond de plan local chargé : %s", p)
		}
	} else {
		log.Println("ℹ️  fond.mbtiles non trouvé — le frontend utilisera CartoCDN")
	}

	// 2. Données vectorielles master
	if p := findFile("geogthd3_master.mbtiles"); p != "" {
		srv.masterData, err = openMBTiles(p)
		if err != nil {
			log.Printf("❌ Erreur ouverture geogthd3_master.mbtiles : %v", err)
		} else {
			log.Printf("✅ Fichier vectoriel MASTER chargé : %s", p)
		}
	} else {
		log.Println("⚠️  geogthd3_master.mbtiles non trouvé ! Lance l'exporteur d'abord.")
	}

	// 3. Plans de boîte SQLite
	if p := findFile("pdb.db"); p != "" {
		pdbDB, err := sql.Open("sqlite", p+"?mode=ro&_cache_size=50000")
		if err != nil {
			log.Printf("⚠️  pdb.db : %v", err)
		} else {
			srv.pdbDB = pdbDB
			var count int
			pdbDB.QueryRow("SELECT COUNT(*) FROM plans").Scan(&count)
			log.Printf("✅ Plans SQLite : %d boîtes (%s)", count, p)
		}
	} else {
		log.Println("ℹ️  pdb.db non trouvé — plans de boîte indisponibles")
	}

	log.Printf("🚀 Serveur démarré → http://localhost:8080")
	log.Fatal(http.ListenAndServe(":8080", srv.routes()))
}
