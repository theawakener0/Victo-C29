package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var ErrUserExists = errors.New("user already exists")

type DBStore struct {
	db *sql.DB
}

func NewDBStore(dbPath string) (*DBStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, fmt.Errorf("ensure data directory: %w", err)
	}

	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	store := &DBStore{db: db}
	if err := store.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}

	return store, nil
}

func (s *DBStore) Close() error {
	return s.db.Close()
}

func (s *DBStore) initSchema() error {
	schema := `
	CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT NOT NULL UNIQUE,
		password TEXT NOT NULL,
		full_name TEXT,
		phone TEXT,
		is_admin INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	);
    CREATE TABLE IF NOT EXISTS posts (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        title TEXT NOT NULL,
        content TEXT NOT NULL,
        date TEXT NOT NULL,
		committee TEXT,
        created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS videos (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        title TEXT NOT NULL,
        url TEXT NOT NULL,
        image TEXT NOT NULL,
        created_at TEXT NOT NULL
    );
	CREATE TABLE IF NOT EXISTS chats (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		message TEXT NOT NULL,
		created_at TEXT NOT NULL,
		FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
	);
	CREATE TABLE IF NOT EXISTS chat_tasks (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		title TEXT NOT NULL,
		description TEXT,
		status TEXT NOT NULL DEFAULT 'todo',
		priority TEXT NOT NULL DEFAULT 'medium',
		due_date TEXT,
		created_by INTEGER NOT NULL,
		assigned_to INTEGER,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		FOREIGN KEY (created_by) REFERENCES users (id) ON DELETE RESTRICT,
		FOREIGN KEY (assigned_to) REFERENCES users (id) ON DELETE SET NULL
	);
	CREATE TABLE IF NOT EXISTS chat_task_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id INTEGER NOT NULL,
		label TEXT NOT NULL,
		is_done INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		FOREIGN KEY (task_id) REFERENCES chat_tasks (id) ON DELETE CASCADE
	);
`

	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}

	if _, err := s.db.Exec("ALTER TABLE users ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0"); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("ensure is_admin column: %w", err)
		}
	}

	if _, err := s.db.Exec("ALTER TABLE users ADD COLUMN full_name TEXT"); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("ensure full_name column: %w", err)
		}
	}

	if _, err := s.db.Exec("ALTER TABLE users ADD COLUMN phone TEXT"); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("ensure phone column: %w", err)
		}
	}

	if _, err := s.db.Exec("ALTER TABLE posts ADD COLUMN committee TEXT"); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("ensure posts committee column: %w", err)
		}
	}

	return nil
}

func (s *DBStore) BootstrapFromJSON() error {
	if err := s.bootstrapPostsFromJSON(); err != nil {
		return err
	}

	if err := s.bootstrapVideosFromJSON(); err != nil {
		return err
	}

	if err := s.bootstrapUsersFromJSON(); err != nil {
		return err
	}

	return nil
}

func (s *DBStore) CreatePost(p Post) error {
	committee := normalizeCommitteeKey(p.Committee)
	_, err := s.db.Exec(
		"INSERT INTO posts (title, content, date, committee, created_at) VALUES (?, ?, ?, ?, ?)",
		p.Title,
		p.Content,
		p.Date,
		committee,
		time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("create post: %w", err)
	}

	return nil
}

func (s *DBStore) GetPosts() (map[string][]Post, error) {
	rows, err := s.db.Query("SELECT id, title, content, date, committee FROM posts ORDER BY date DESC, id DESC")
	if err != nil {
		return nil, fmt.Errorf("query posts: %w", err)
	}
	defer rows.Close()

	var posts []Post
	for rows.Next() {
		var p Post
		var committee sql.NullString
		if err := rows.Scan(&p.ID, &p.Title, &p.Content, &p.Date, &committee); err != nil {
			return nil, fmt.Errorf("scan post: %w", err)
		}
		p.Committee = normalizeCommitteeKey(committee.String)
		posts = append(posts, p)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate posts: %w", err)
	}

	return map[string][]Post{"Posts": posts}, nil
}

func (s *DBStore) GetPost(id int) (Post, error) {
	var p Post
	row := s.db.QueryRow("SELECT id, title, content, date, committee FROM posts WHERE id = ?", id)
	var committee sql.NullString
	if err := row.Scan(&p.ID, &p.Title, &p.Content, &p.Date, &committee); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Post{}, sql.ErrNoRows
		}
		return Post{}, fmt.Errorf("get post: %w", err)
	}
	p.Committee = normalizeCommitteeKey(committee.String)
	return p, nil
}

func (s *DBStore) UpdatePost(p Post) error {
	committee := normalizeCommitteeKey(p.Committee)
	_, err := s.db.Exec(
		"UPDATE posts SET title = ?, content = ?, date = ?, committee = ? WHERE id = ?",
		p.Title,
		p.Content,
		p.Date,
		committee,
		p.ID,
	)
	if err != nil {
		return fmt.Errorf("update post: %w", err)
	}
	return nil
}

func (s *DBStore) DeletePost(id int) error {
	_, err := s.db.Exec("DELETE FROM posts WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete post: %w", err)
	}
	return nil
}

func (s *DBStore) CreateVideo(v Video) error {
	_, err := s.db.Exec(
		"INSERT INTO videos (title, url, image, created_at) VALUES (?, ?, ?, ?)",
		v.Title,
		v.URL,
		v.Image,
		time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("create video: %w", err)
	}

	return nil
}

func (s *DBStore) GetVideos() (map[string][]Video, error) {
	rows, err := s.db.Query("SELECT id, title, url, image FROM videos ORDER BY id DESC")
	if err != nil {
		return nil, fmt.Errorf("query videos: %w", err)
	}
	defer rows.Close()

	var videos []Video
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.ID, &v.Title, &v.URL, &v.Image); err != nil {
			return nil, fmt.Errorf("scan video: %w", err)
		}
		videos = append(videos, v)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate videos: %w", err)
	}

	return map[string][]Video{"Videos": videos}, nil
}

func (s *DBStore) GetVideo(id int) (Video, error) {
	var v Video
	row := s.db.QueryRow("SELECT id, title, url, image FROM videos WHERE id = ?", id)
	if err := row.Scan(&v.ID, &v.Title, &v.URL, &v.Image); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Video{}, sql.ErrNoRows
		}
		return Video{}, fmt.Errorf("get video: %w", err)
	}
	return v, nil
}

func (s *DBStore) UpdateVideo(v Video) error {
	_, err := s.db.Exec(
		"UPDATE videos SET title = ?, url = ?, image = ? WHERE id = ?",
		v.Title,
		v.URL,
		v.Image,
		v.ID,
	)
	if err != nil {
		return fmt.Errorf("update video: %w", err)
	}
	return nil
}

func (s *DBStore) DeleteVideo(id int) error {
	_, err := s.db.Exec("DELETE FROM videos WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete video: %w", err)
	}
	return nil
}

func (s *DBStore) CreateUser(u User) error {
	exists, err := s.userExists(u.Username)
	if err != nil {
		return err
	}
	if exists {
		return ErrUserExists
	}

	adminFlag := 0
	if u.IsAdmin {
		adminFlag = 1
	}

	_, err = s.db.Exec(
		"INSERT INTO users (username, password, full_name, phone, is_admin, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		u.Username,
		u.Password,
		u.FullName,
		u.Phone,
		adminFlag,
		time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}

	return nil
}

func (s *DBStore) AuthenticateUser(username, password string) (*User, error) {
	var userID int
	var storedPassword string
	var isAdminInt int
	var fullName sql.NullString
	var phone sql.NullString
	err := s.db.QueryRow("SELECT id, password, is_admin, full_name, phone FROM users WHERE username = ?", username).Scan(&userID, &storedPassword, &isAdminInt, &fullName, &phone)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fetch user: %w", err)
	}

	if storedPassword != password {
		return nil, nil
	}

	return &User{
		ID:       userID,
		Username: username,
		Password: storedPassword,
		FullName: fullName.String,
		Phone:    phone.String,
		IsAdmin:  isAdminInt == 1,
	}, nil
}

func (s *DBStore) userExists(username string) (bool, error) {
	var value int
	err := s.db.QueryRow("SELECT 1 FROM users WHERE username = ? LIMIT 1", username).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check user exists: %w", err)
	}

	return true, nil
}

func (s *DBStore) EnsureAdminUser(username, password string) error {
	var storedPassword string
	var isAdminInt int
	var fullName sql.NullString
	var phone sql.NullString
	err := s.db.QueryRow("SELECT password, is_admin, full_name, phone FROM users WHERE username = ?", username).Scan(&storedPassword, &isAdminInt, &fullName, &phone)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, execErr := s.db.Exec(
			"INSERT INTO users (username, password, full_name, phone, is_admin, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			username,
			password,
			"Administrator",
			"",
			1,
			time.Now().UTC().Format(time.RFC3339),
		)
		if execErr != nil {
			return fmt.Errorf("create admin user: %w", execErr)
		}
	case err != nil:
		return fmt.Errorf("ensure admin lookup: %w", err)
	default:
		if isAdminInt == 0 {
			if _, execErr := s.db.Exec("UPDATE users SET is_admin = 1 WHERE username = ?", username); execErr != nil {
				return fmt.Errorf("promote admin user: %w", execErr)
			}
		}
		if !fullName.Valid || strings.TrimSpace(fullName.String) == "" {
			if _, execErr := s.db.Exec("UPDATE users SET full_name = ? WHERE username = ?", "Administrator", username); execErr != nil {
				return fmt.Errorf("ensure admin full name: %w", execErr)
			}
		}
		if !phone.Valid {
			if _, execErr := s.db.Exec("UPDATE users SET phone = ? WHERE username = ?", "", username); execErr != nil {
				return fmt.Errorf("ensure admin phone: %w", execErr)
			}
		}
	}

	return nil
}

func (s *DBStore) bootstrapPostsFromJSON() error {
	count, err := s.countRows("posts")
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	payload, err := readLegacyPosts()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("load legacy posts: %w", err)
	}

	posts := payload["Posts"]
	for _, p := range posts {
		if strings.TrimSpace(p.Title) == "" || strings.TrimSpace(p.Content) == "" {
			continue
		}
		if strings.TrimSpace(p.Date) == "" {
			p.Date = time.Now().Format("2006-01-02")
		}
		if err := s.CreatePost(p); err != nil {
			return err
		}
	}

	return nil
}

func (s *DBStore) bootstrapVideosFromJSON() error {
	count, err := s.countRows("videos")
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	payload, err := readLegacyVideos()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("load legacy videos: %w", err)
	}

	videos := payload["Videos"]
	for _, v := range videos {
		if strings.TrimSpace(v.Title) == "" || strings.TrimSpace(v.URL) == "" {
			continue
		}
		if err := s.CreateVideo(v); err != nil {
			return err
		}
	}

	return nil
}

func (s *DBStore) bootstrapUsersFromJSON() error {
	count, err := s.countRows("users")
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	payload, err := readLegacyUsers()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("load legacy users: %w", err)
	}

	users := payload["Users"]
	for _, u := range users {
		if strings.TrimSpace(u.Username) == "" || strings.TrimSpace(u.Password) == "" {
			continue
		}
		if err := s.CreateUser(u); err != nil {
			if errors.Is(err, ErrUserExists) {
				continue
			}
			return err
		}
	}

	return nil
}

func (s *DBStore) countRows(table string) (int, error) {
	var count int
	query := fmt.Sprintf("SELECT COUNT(*) FROM %s", table)
	if err := s.db.QueryRow(query).Scan(&count); err != nil {
		return 0, fmt.Errorf("count %s: %w", table, err)
	}
	return count, nil
}

func readLegacyPosts() (map[string][]Post, error) {
	raw, err := os.ReadFile(PostFileName)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return map[string][]Post{"Posts": []Post{}}, nil
	}

	var payload map[string][]Post
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal posts: %w", err)
	}

	if payload == nil {
		payload = map[string][]Post{"Posts": []Post{}}
	}

	if _, ok := payload["Posts"]; !ok {
		payload["Posts"] = []Post{}
	}

	return payload, nil
}

func readLegacyVideos() (map[string][]Video, error) {
	raw, err := os.ReadFile(VideoFileName)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return map[string][]Video{"Videos": []Video{}}, nil
	}

	var payload map[string][]Video
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal videos: %w", err)
	}

	if payload == nil {
		payload = map[string][]Video{"Videos": []Video{}}
	}

	if _, ok := payload["Videos"]; !ok {
		payload["Videos"] = []Video{}
	}

	return payload, nil
}

func readLegacyUsers() (map[string][]User, error) {
	raw, err := os.ReadFile(UserFileName)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return map[string][]User{"Users": []User{}}, nil
	}

	var payload map[string][]User
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal users: %w", err)
	}

	if payload == nil {
		payload = map[string][]User{"Users": []User{}}
	}

	if _, ok := payload["Users"]; !ok {
		payload["Users"] = []User{}
	}

	return payload, nil
}

func (s *DBStore) CreateChatMessage(userID int, message string) error {
	_, err := s.db.Exec(
		"INSERT INTO chats (user_id, message, created_at) VALUES (?, ?, ?)",
		userID,
		message,
		time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("create chat message: %w", err)
	}

	return nil
}

func (s *DBStore) DeleteChatMessage(messageID int) error {
	if messageID <= 0 {
		return errors.New("invalid message id")
	}

	if _, err := s.db.Exec("DELETE FROM chats WHERE id = ?", messageID); err != nil {
		return fmt.Errorf("delete chat message: %w", err)
	}

	return nil
}

func (s *DBStore) GetChatMessages(limit int) ([]ChatMessage, error) {
	baseQuery := `
		SELECT c.id, c.user_id, c.message, c.created_at,
			cu.full_name, cu.username
		FROM chats c
		LEFT JOIN users cu ON cu.id = c.user_id
		ORDER BY c.created_at ASC, c.id ASC
	`

	var rows *sql.Rows
	var err error
	if limit > 0 {
		query := baseQuery + " LIMIT ?"
		rows, err = s.db.Query(query, limit)
	} else {
		rows, err = s.db.Query(baseQuery)
	}
	if err != nil {
		return nil, fmt.Errorf("query chat messages: %w", err)
	}
	defer rows.Close()

	messages := make([]ChatMessage, 0, 32)
	for rows.Next() {
		var msg ChatMessage
		var createdAtRaw string
		var fullName sql.NullString
		var username sql.NullString
		if err := rows.Scan(&msg.ID, &msg.AuthorID, &msg.Body, &createdAtRaw, &fullName, &username); err != nil {
			return nil, fmt.Errorf("scan chat message: %w", err)
		}

		msg.AuthorName = chooseDisplayName(fullName, username.String)
		parsed, parseErr := time.Parse(time.RFC3339, createdAtRaw)
		if parseErr == nil {
			msg.CreatedAt = parsed
			msg.CreatedAtHuman = humanizeTimestamp(parsed)
		}

		messages = append(messages, msg)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chat messages: %w", err)
	}

	return messages, nil
}

func (s *DBStore) GetAdminUsers() ([]User, error) {
	rows, err := s.db.Query("SELECT id, username, full_name, phone, is_admin FROM users WHERE is_admin = 1 ORDER BY COALESCE(NULLIF(full_name, ''), username)")
	if err != nil {
		return nil, fmt.Errorf("query admin users: %w", err)
	}
	defer rows.Close()

	admins := make([]User, 0, 8)
	for rows.Next() {
		var u User
		var fullName sql.NullString
		var phone sql.NullString
		var isAdminInt int
		if err := rows.Scan(&u.ID, &u.Username, &fullName, &phone, &isAdminInt); err != nil {
			return nil, fmt.Errorf("scan admin user: %w", err)
		}

		u.FullName = strings.TrimSpace(fullName.String)
		u.Phone = strings.TrimSpace(phone.String)
		u.IsAdmin = isAdminInt == 1
		admins = append(admins, u)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate admin users: %w", err)
	}

	return admins, nil
}

func (s *DBStore) FindUserByUsername(username string) (User, error) {
	var user User
	row := s.db.QueryRow(`
		SELECT id, username, password, COALESCE(full_name, ''), COALESCE(phone, ''), is_admin
		FROM users
		WHERE LOWER(username) = LOWER(?)
		LIMIT 1
	`, strings.TrimSpace(username))

	var fullName string
	var phone string
	var isAdminInt int
	if err := row.Scan(&user.ID, &user.Username, &user.Password, &fullName, &phone, &isAdminInt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, sql.ErrNoRows
		}
		return User{}, fmt.Errorf("find user by username: %w", err)
	}

	user.FullName = strings.TrimSpace(fullName)
	user.Phone = strings.TrimSpace(phone)
	user.IsAdmin = isAdminInt == 1
	return user, nil
}

func (s *DBStore) CreateChatTask(title, description, status, priority, dueDate string, createdBy int, assignedTo *int) (int, error) {
	due := sql.NullString{}
	if strings.TrimSpace(dueDate) != "" {
		due = sql.NullString{String: strings.TrimSpace(dueDate), Valid: true}
	}

	assignee := sql.NullInt64{}
	if assignedTo != nil {
		assignee = sql.NullInt64{Int64: int64(*assignedTo), Valid: true}
	}

	timestamp := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(
		"INSERT INTO chat_tasks (title, description, status, priority, due_date, created_by, assigned_to, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		title,
		description,
		status,
		priority,
		due,
		createdBy,
		assignee,
		timestamp,
		timestamp,
	)
	if err != nil {
		return 0, fmt.Errorf("create chat task: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("fetch chat task id: %w", err)
	}

	return int(id), nil
}

func (s *DBStore) GetChatTasks() ([]ChatTask, error) {
	rows, err := s.db.Query(`
		SELECT t.id, t.title, t.description, t.status, t.priority, t.due_date,
		       t.created_by, t.assigned_to, t.created_at, t.updated_at,
		       cu.full_name, cu.username,
		       au.full_name, au.username
		FROM chat_tasks t
		LEFT JOIN users cu ON cu.id = t.created_by
		LEFT JOIN users au ON au.id = t.assigned_to
		ORDER BY CASE t.status WHEN 'done' THEN 1 ELSE 0 END,
		         CASE t.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 ELSE 3 END,
		         COALESCE(NULLIF(t.due_date, ''), '9999-12-31'),
		         t.created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("query chat tasks: %w", err)
	}
	defer rows.Close()

	tasks := make([]ChatTask, 0, 16)
	for rows.Next() {
		var task ChatTask
		var due sql.NullString
		var assigned sql.NullInt64
		var createdAtRaw string
		var updatedAtRaw string
		var creatorFull sql.NullString
		var creatorUsername sql.NullString
		var assigneeFull sql.NullString
		var assigneeUsername sql.NullString
		if err := rows.Scan(
			&task.ID,
			&task.Title,
			&task.Description,
			&task.Status,
			&task.Priority,
			&due,
			&task.CreatedByID,
			&assigned,
			&createdAtRaw,
			&updatedAtRaw,
			&creatorFull,
			&creatorUsername,
			&assigneeFull,
			&assigneeUsername,
		); err != nil {
			return nil, fmt.Errorf("scan chat task: %w", err)
		}

		task.CreatedByName = chooseDisplayName(creatorFull, creatorUsername.String)
		if assigned.Valid {
			assigneeID := int(assigned.Int64)
			task.AssignedToID = &assigneeID
			task.AssignedToName = chooseDisplayName(assigneeFull, assigneeUsername.String)
		} else {
			task.AssignedToName = ""
		}

		task.DueDate = strings.TrimSpace(due.String)

		if parsed, parseErr := time.Parse(time.RFC3339, createdAtRaw); parseErr == nil {
			task.CreatedAt = parsed
			task.CreatedAtHuman = humanizeTimestamp(parsed)
		}

		if parsed, parseErr := time.Parse(time.RFC3339, updatedAtRaw); parseErr == nil {
			task.UpdatedAt = parsed
			task.UpdatedAtHuman = humanizeTimestamp(parsed)
		}

		tasks = append(tasks, task)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chat tasks: %w", err)
	}

	for idx := range tasks {
		items, err := s.fetchTaskItems(tasks[idx].ID)
		if err != nil {
			return nil, err
		}
		tasks[idx].Todos = items
	}

	return tasks, nil
}

func (s *DBStore) fetchTaskItems(taskID int) ([]ChatTaskItem, error) {
	rows, err := s.db.Query("SELECT id, task_id, label, is_done, created_at FROM chat_task_items WHERE task_id = ? ORDER BY id ASC", taskID)
	if err != nil {
		return nil, fmt.Errorf("query task items: %w", err)
	}
	defer rows.Close()

	items := make([]ChatTaskItem, 0, 4)
	for rows.Next() {
		var item ChatTaskItem
		var isDoneInt int
		var createdAtRaw string
		if err := rows.Scan(&item.ID, &item.TaskID, &item.Label, &isDoneInt, &createdAtRaw); err != nil {
			return nil, fmt.Errorf("scan task item: %w", err)
		}

		item.IsDone = isDoneInt == 1
		if parsed, parseErr := time.Parse(time.RFC3339, createdAtRaw); parseErr == nil {
			item.CreatedAt = parsed
			item.CreatedAtHuman = humanizeTimestamp(parsed)
		}

		items = append(items, item)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate task items: %w", err)
	}

	return items, nil
}

func (s *DBStore) UpdateChatTaskStatus(taskID int, status string) error {
	_, err := s.db.Exec(
		"UPDATE chat_tasks SET status = ?, updated_at = ? WHERE id = ?",
		status,
		time.Now().UTC().Format(time.RFC3339),
		taskID,
	)
	if err != nil {
		return fmt.Errorf("update chat task status: %w", err)
	}

	return nil
}

func (s *DBStore) UpdateChatTaskAssignment(taskID int, assignedTo *int) error {
	assignee := sql.NullInt64{}
	if assignedTo != nil {
		assignee = sql.NullInt64{Int64: int64(*assignedTo), Valid: true}
	}

	_, err := s.db.Exec(
		"UPDATE chat_tasks SET assigned_to = ?, updated_at = ? WHERE id = ?",
		assignee,
		time.Now().UTC().Format(time.RFC3339),
		taskID,
	)
	if err != nil {
		return fmt.Errorf("update chat task assignment: %w", err)
	}

	return nil
}

func (s *DBStore) AddChatTaskItem(taskID int, label string) error {
	_, err := s.db.Exec(
		"INSERT INTO chat_task_items (task_id, label, created_at) VALUES (?, ?, ?)",
		taskID,
		label,
		time.Now().UTC().Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("create task todo: %w", err)
	}

	if _, err := s.db.Exec("UPDATE chat_tasks SET updated_at = ? WHERE id = ?", time.Now().UTC().Format(time.RFC3339), taskID); err != nil {
		return fmt.Errorf("touch parent task after adding todo: %w", err)
	}

	return nil
}

func (s *DBStore) ToggleChatTaskItem(itemID int, isDone bool) error {
	flag := 0
	if isDone {
		flag = 1
	}

	_, err := s.db.Exec("UPDATE chat_task_items SET is_done = ? WHERE id = ?", flag, itemID)
	if err != nil {
		return fmt.Errorf("toggle task todo: %w", err)
	}

	if _, err := s.db.Exec(
		"UPDATE chat_tasks SET updated_at = ? WHERE id = (SELECT task_id FROM chat_task_items WHERE id = ?)",
		time.Now().UTC().Format(time.RFC3339),
		itemID,
	); err != nil {
		return fmt.Errorf("touch parent task after toggle: %w", err)
	}

	return nil
}

func (s *DBStore) DeleteChatTask(taskID int) error {
	_, err := s.db.Exec("DELETE FROM chat_tasks WHERE id = ?", taskID)
	if err != nil {
		return fmt.Errorf("delete chat task: %w", err)
	}

	return nil
}

func chooseDisplayName(full sql.NullString, username string) string {
	if full.Valid {
		if trimmed := strings.TrimSpace(full.String); trimmed != "" {
			return trimmed
		}
	}
	if strings.TrimSpace(username) == "" {
		return "Unknown"
	}
	return username
}

func humanizeTimestamp(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	return ts.In(time.Local).Format("02 Jan 15:04")
}
