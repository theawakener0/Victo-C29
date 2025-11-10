package main

import (
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/sessions"
)

type Post struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	Date      string `json:"date"`
	Committee string `json:"committee"`
}

type User struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
	Password string `json:"password"`
	FullName string `json:"full_name"`
	Phone    string `json:"phone"`
	IsAdmin  bool   `json:"is_admin"`
}

type AdminEventHub struct {
	mu      sync.Mutex
	clients map[chan string]struct{}
}

func NewAdminEventHub() *AdminEventHub {
	return &AdminEventHub{
		clients: make(map[chan string]struct{}),
	}
}

func (h *AdminEventHub) Register() chan string {
	ch := make(chan string, 4)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *AdminEventHub) Unregister(ch chan string) {
	h.mu.Lock()
	if _, ok := h.clients[ch]; ok {
		delete(h.clients, ch)
		close(ch)
	}
	h.mu.Unlock()
}

func (h *AdminEventHub) Broadcast(event string) {
	h.mu.Lock()
	for ch := range h.clients {
		select {
		case ch <- event:
		default:
		}
	}
	h.mu.Unlock()
}

type Video struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Image string `json:"image"`
}

type Committee struct {
	Key     string
	Name    string
	Summary string
	Aliases []string
}

type ChatMessage struct {
	ID             int
	AuthorID       int
	AuthorName     string
	Body           string
	CreatedAt      time.Time
	CreatedAtHuman string
	IsMine         bool
}

type ChatTaskItem struct {
	ID             int
	TaskID         int
	Label          string
	IsDone         bool
	CreatedAt      time.Time
	CreatedAtHuman string
}

type ChatTask struct {
	ID               int
	Title            string
	Description      string
	Status           string
	Priority         string
	DueDate          string
	CreatedByID      int
	CreatedByName    string
	AssignedToID     *int
	AssignedToName   string
	AssignedToValue  int
	HasAssignee      bool
	CreatedAt        time.Time
	CreatedAtHuman   string
	UpdatedAt        time.Time
	UpdatedAtHuman   string
	Todos            []ChatTaskItem
	StatusLabel      string
	PriorityLabel    string
	DueDateHuman     string
	IsOverdue        bool
	OutstandingTodos int
	CompletedTodos   int
}

type TaskFilter struct {
	Status   string
	Priority string
	Query    string
}

type TaskSummary struct {
	Total      int
	Todo       int
	InProgress int
	Blocked    int
	Done       int
	Urgent     int
	High       int
	Medium     int
	Low        int
}

type AdminHubViewData struct {
	Messages            []ChatMessage
	Tasks               []ChatTask
	AdminUsers          []User
	TaskSummary         TaskSummary
	TaskFilter          TaskFilter
	TaskStatusOptions   []SelectOption
	TaskPriorityOptions []SelectOption
}

type SelectOption struct {
	Value string
	Label string
}

type PageData struct {
	Posts            map[string][]Post
	Videos           map[string][]Video
	Committees       []Committee
	CommitteePosts   []Post
	CurrentCommittee *Committee
	IsAuth           bool
	IsAdmin          bool
	EditPost         *Post
	EditVideo        *Video
	AdminHub         AdminHubViewData
	CurrentUserID    int
	CurrentUserName  string
}

var (
	taskStatusOptions = []SelectOption{
		{Value: "todo", Label: "To Do"},
		{Value: "in_progress", Label: "In Progress"},
		{Value: "blocked", Label: "Blocked"},
		{Value: "done", Label: "Done"},
	}
	taskPriorityOptions = []SelectOption{
		{Value: "low", Label: "Low"},
		{Value: "medium", Label: "Medium"},
		{Value: "high", Label: "High"},
		{Value: "urgent", Label: "Urgent"},
	}
	validTaskStatuses = map[string]struct{}{
		"todo":        {},
		"in_progress": {},
		"blocked":     {},
		"done":        {},
	}
	validTaskPriorities = map[string]struct{}{
		"low":    {},
		"medium": {},
		"high":   {},
		"urgent": {},
	}
)

var adminEventHub = NewAdminEventHub()

func parseAdminHubTemplates() (*template.Template, error) {
	return template.ParseFiles(
		"view/admin/hub.html",
		"view/admin/partials/chat.html",
		"view/admin/partials/tasks.html",
		"view/partials/nav.html",
	)
}

func formatSSEvent(eventType, data string) string {
	if strings.TrimSpace(data) == "" {
		data = "noop"
	}
	return fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, data)
}

func broadcastAdminEvent(eventType string) {
	payload := fmt.Sprintf("%d", time.Now().UnixNano())
	adminEventHub.Broadcast(formatSSEvent(eventType, payload))
}

var committees = []Committee{
	{
		Key:     "sports",
		Name:    "Sports Committee",
		Summary: "Leads athletics, intramurals, and campus spirit events.",
		Aliases: []string{"athletics", "sports committee"},
	},
	{
		Key:     "social",
		Name:    "Social Committee",
		Summary: "Plans mixers, welcome events, and cohort traditions.",
		Aliases: []string{"social committee"},
	},
	{
		Key:     "cultural",
		Name:    "Cultural Committee",
		Summary: "Celebrates heritage nights, arts showcases, and shared identities.",
		Aliases: []string{"culture", "cultral", "cultural committee"},
	},
	{
		Key:     "science",
		Name:    "Science Committee",
		Summary: "Hosts innovation labs, research spotlights, and STEM outreach.",
		Aliases: []string{"stem", "science committee"},
	},
	{
		Key:     "art",
		Name:    "Art Committee",
		Summary: "Curates galleries, performances, and creative workshops.",
		Aliases: []string{"arts", "art committee"},
	},
}

func canonicalizeCommitteeToken(raw string) string {
	cleaned := strings.TrimSpace(strings.ToLower(raw))
	cleaned = strings.TrimPrefix(cleaned, "/")
	cleaned = strings.TrimSuffix(cleaned, "/")
	cleaned = strings.TrimSuffix(cleaned, ".html")
	cleaned = strings.ReplaceAll(cleaned, "_", " ")
	cleaned = strings.ReplaceAll(cleaned, "-", " ")
	cleaned = strings.ReplaceAll(cleaned, "committee", " committee")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	return cleaned
}

func normalizeCommitteeKey(raw string) string {
	candidate := canonicalizeCommitteeToken(raw)
	if candidate == "" {
		return ""
	}

	for _, committee := range committees {
		if candidate == canonicalizeCommitteeToken(committee.Key) {
			return committee.Key
		}
		if candidate == canonicalizeCommitteeToken(committee.Name) {
			return committee.Key
		}
		for _, alias := range committee.Aliases {
			if candidate == canonicalizeCommitteeToken(alias) {
				return committee.Key
			}
		}
	}

	return ""
}

func committeeByKey(key string) (Committee, bool) {
	canonical := normalizeCommitteeKey(key)
	if canonical == "" {
		return Committee{}, false
	}

	for _, committee := range committees {
		if committee.Key == canonical {
			return committee, true
		}
	}

	return Committee{}, false
}

func filterPostsByCommittee(posts []Post, key string) []Post {
	canonical := normalizeCommitteeKey(key)
	if canonical == "" {
		return []Post{}
	}

	filtered := make([]Post, 0, len(posts))
	for _, post := range posts {
		if normalizeCommitteeKey(post.Committee) == canonical {
			filtered = append(filtered, post)
		}
	}

	return filtered
}

func loadAdminCollabData(store *DBStore, currentUserID int, filter TaskFilter) (AdminHubViewData, error) {
	data := AdminHubViewData{
		TaskStatusOptions:   taskStatusOptions,
		TaskPriorityOptions: taskPriorityOptions,
	}

	filter = sanitizeTaskFilter(filter)
	data.TaskFilter = filter

	messages, err := store.GetChatMessages(0)
	if err != nil {
		return data, err
	}
	for i := range messages {
		if currentUserID > 0 && messages[i].AuthorID == currentUserID {
			messages[i].IsMine = true
		}
		if strings.TrimSpace(messages[i].AuthorName) == "" {
			messages[i].AuthorName = "Unknown Admin"
		}
	}
	data.Messages = messages

	tasksFromStore, err := store.GetChatTasks()
	if err != nil {
		return data, err
	}

	summary := TaskSummary{}
	filtered := make([]ChatTask, 0, len(tasksFromStore))
	for _, task := range tasksFromStore {
		summary.Total++
		switch task.Status {
		case "todo":
			summary.Todo++
		case "in_progress":
			summary.InProgress++
		case "blocked":
			summary.Blocked++
		case "done":
			summary.Done++
		}
		switch task.Priority {
		case "urgent":
			summary.Urgent++
		case "high":
			summary.High++
		case "medium":
			summary.Medium++
		case "low":
			summary.Low++
		}

		task.StatusLabel = optionLabel(taskStatusOptions, task.Status, titleize(task.Status))
		task.PriorityLabel = optionLabel(taskPriorityOptions, task.Priority, titleize(task.Priority))
		task.OutstandingTodos, task.CompletedTodos = countTodos(task.Todos)
		task.DueDateHuman, task.IsOverdue = parseDueDate(task.DueDate, task.Status)
		if task.AssignedToID == nil {
			task.AssignedToName = "Unassigned"
			task.HasAssignee = false
			task.AssignedToValue = 0
		} else {
			task.HasAssignee = true
			task.AssignedToValue = *task.AssignedToID
			if strings.TrimSpace(task.AssignedToName) == "" {
				task.AssignedToName = "Assigned Admin"
			}
		}

		if matchesTaskFilter(task, filter) {
			filtered = append(filtered, task)
		}
	}

	data.Tasks = filtered
	data.TaskSummary = summary

	admins, err := store.GetAdminUsers()
	if err != nil {
		return data, err
	}
	data.AdminUsers = admins

	return data, nil
}

const PostFileName = "data/posts_data.json"
const UserFileName = "data/users_data.json"
const VideoFileName = "data/videos_data.json"
const DatabaseFileName = "data/victoweb.db"
const DefaultAdminUsername = "admin"
const DefaultAdminPassword = "admin123"
const maxChatMessageLength = 4000
const maxTaskTitleLength = 200
const maxTaskDescriptionLength = 4000
const maxTodoLabelLength = 500
const adminSSEEventChat = "chat"
const adminSSEEventTasks = "tasks"
const adminSSEEventHeartbeat = "heartbeat"
const adminChatSystemMessage = "Executive Coordination Hub ready. Log action items and updates here."
const landingChatSystemMessage = "Welcome to the Executive Coordination Hub. Use /task create to open a new task, /todo to add checklist items."

var store = sessions.NewCookieStore([]byte("super-secret-key-underscore-very-long-naughty-secret"))
var globalDBStore *DBStore

func main() {
	dbStore, err := NewDBStore(DatabaseFileName)
	if err != nil {
		log.Fatalf("[!] Failed to initialize database: %s", err)
	}
	globalDBStore = dbStore
	defer func() {
		if err := dbStore.Close(); err != nil {
			log.Printf("[!] Failed to close database: %s", err)
		}
	}()

	if err := dbStore.BootstrapFromJSON(); err != nil {
		log.Printf("[!] Error importing legacy JSON data: %s", err)
	}

	if err := dbStore.EnsureAdminUser(DefaultAdminUsername, DefaultAdminPassword); err != nil {
		log.Printf("[!] Failed to ensure admin user: %s", err)
	}

	templ := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)
		userID := 0
		if auth {
			var ok bool
			userID, ok = sessionUserID(session)
			if !ok {
				userID = 0
			}
		}
		username := sessionUsername(session)

		posts, err := dbStore.GetPosts()
		if err != nil {
			http.Error(w, "failed to load posts", http.StatusInternalServerError)
			return
		}

		videos, err := dbStore.GetVideos()
		if err != nil {
			http.Error(w, "failed to load videos", http.StatusInternalServerError)
			return
		}

		var adminHub AdminHubViewData
		if auth && isAdmin {
			adminHub, err = loadAdminCollabData(dbStore, userID, TaskFilter{})
			if err != nil {
				http.Error(w, "failed to load admin workspace", http.StatusInternalServerError)
				return
			}

			adminHub.Messages = ensureSystemChatMessage(adminHub.Messages, landingChatSystemMessage)
		}

		data := PageData{
			Posts:           posts,
			Videos:          videos,
			Committees:      committees,
			IsAuth:          auth,
			IsAdmin:         isAdmin,
			AdminHub:        adminHub,
			CurrentUserID:   userID,
			CurrentUserName: username,
		}

		tmpl := template.Must(template.ParseFiles("index.html", "view/partials/nav.html"))
		if err := tmpl.Execute(w, data); err != nil {
			log.Printf("[!] error rendering home: %s", err)
		}
	}

	login := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		username := r.PostFormValue("username")
		password := r.PostFormValue("password")

		if username == "" || password == "" {
			http.Error(w, "missing fields", http.StatusBadRequest)
			return

		}

		user, err := dbStore.AuthenticateUser(username, password)
		if err != nil {
			http.Error(w, "authentication error", http.StatusInternalServerError)
			return
		}

		if user != nil {
			session, err := store.Get(r, "auth-session")
			if err != nil {
				http.Error(w, "Session error", http.StatusInternalServerError)
				return
			}

			session.Values["authenticated"] = true
			session.Values["username"] = username
			session.Values["is_admin"] = user.IsAdmin
			session.Values["user_id"] = user.ID
			if err := session.Save(r, w); err != nil {
				http.Error(w, "Failed to save session", http.StatusInternalServerError)
				return
			}

			w.Header().Set("HX-Redirect", "/")
			w.WriteHeader(http.StatusCreated)

		} else {
			http.Error(w, "Invalid credentials", http.StatusUnauthorized)
		}

	}

	signup := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		fullName := strings.TrimSpace(r.PostFormValue("full_name"))
		phone := strings.TrimSpace(r.PostFormValue("phone"))
		username := strings.TrimSpace(r.PostFormValue("username"))
		password := strings.TrimSpace(r.PostFormValue("password"))

		if fullName == "" || phone == "" || username == "" || password == "" {
			http.Error(w, "missing fields", http.StatusBadRequest)
			return
		}

		NewUser := User{
			FullName: fullName,
			Phone:    phone,
			Username: username,
			Password: password,
		}

		if err := dbStore.CreateUser(NewUser); err != nil {
			if errors.Is(err, ErrUserExists) {
				http.Error(w, "username already taken", http.StatusConflict)
				return
			}

			log.Printf("[!] Error saving user: %s", err)
			http.Error(w, "failed to save data", http.StatusInternalServerError)
			return
		}
		w.Header().Set("HX-Redirect", "/login.html")
		w.WriteHeader(http.StatusCreated)

	}

	logout := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		session.Options.MaxAge = -1

		if err := session.Save(r, w); err != nil {
			http.Error(w, "Failed to destroy session", http.StatusInternalServerError)
			return
		}

		w.Header().Set("HX-Redirect", "/login.html")
		w.WriteHeader(http.StatusSeeOther)
	}

	postsTempl := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)

		posts, err := dbStore.GetPosts()
		if err != nil {
			http.Error(w, "failed to load posts", http.StatusInternalServerError)
			return
		}
		videos, err := dbStore.GetVideos()
		if err != nil {
			http.Error(w, "failed to load videos", http.StatusInternalServerError)
			return
		}

		data := PageData{
			Posts:      posts,
			Videos:     videos,
			Committees: committees,
			IsAuth:     auth,
			IsAdmin:    isAdmin,
		}
		tmpl := template.Must(template.ParseFiles("view/posts.html", "view/partials/nav.html"))
		_ = tmpl.Execute(w, data)
	}

	createPosts := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)

		posts, err := dbStore.GetPosts()
		if err != nil {
			http.Error(w, "failed to load posts", http.StatusInternalServerError)
			return
		}
		videos, err := dbStore.GetVideos()
		if err != nil {
			http.Error(w, "failed to load videos", http.StatusInternalServerError)
			return
		}

		data := PageData{
			Posts:      posts,
			Videos:     videos,
			Committees: committees,
			IsAuth:     auth,
			IsAdmin:    isAdmin,
		}
		tmpl := template.Must(template.ParseFiles("view/create-posts.html", "view/partials/nav.html"))
		_ = tmpl.Execute(w, data)
	}
	addPosts := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		title := r.PostFormValue("post-title")
		content := r.PostFormValue("post-content")
		committee := normalizeCommitteeKey(r.PostFormValue("committee"))
		date := time.Now().Format("2006-01-02")

		if title == "" || content == "" || date == "" {
			http.Error(w, "missing fields", http.StatusBadRequest)
			return
		}

		NewPost := Post{
			Title:     title,
			Content:   content,
			Date:      date,
			Committee: committee,
		}

		if err := dbStore.CreatePost(NewPost); err != nil {
			log.Printf("[!] Error saving post: %s", err)
			http.Error(w, "failed to save data", http.StatusInternalServerError)
			return
		}
		w.Header().Set("HX-Redirect", "/posts.html")
		w.WriteHeader(http.StatusCreated)

	}

	showEditPost := func(w http.ResponseWriter, r *http.Request, postID int) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)

		post, err := dbStore.GetPost(postID)
		if err != nil {
			http.Error(w, "post not found", http.StatusNotFound)
			return
		}

		data := PageData{
			IsAuth:     auth,
			IsAdmin:    isAdmin,
			EditPost:   &post,
			Committees: committees,
		}

		tmpl := template.Must(template.ParseFiles("view/edit-post.html", "view/partials/nav.html"))
		_ = tmpl.Execute(w, data)
	}

	updatePostHandler := func(w http.ResponseWriter, r *http.Request, postID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		title := strings.TrimSpace(r.PostFormValue("post-title"))
		content := strings.TrimSpace(r.PostFormValue("post-content"))
		committee := normalizeCommitteeKey(r.PostFormValue("committee"))

		if title == "" || content == "" {
			http.Error(w, "missing fields", http.StatusBadRequest)
			return
		}

		post, err := dbStore.GetPost(postID)
		if err != nil {
			http.Error(w, "post not found", http.StatusNotFound)
			return
		}

		post.Title = title
		post.Content = content
		post.Committee = committee

		if err := dbStore.UpdatePost(post); err != nil {
			log.Printf("[!] Error updating post %d: %s", postID, err)
			http.Error(w, "failed to update post", http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/posts.html", http.StatusSeeOther)
	}

	deletePostHandler := func(w http.ResponseWriter, r *http.Request, postID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		if err := dbStore.DeletePost(postID); err != nil {
			log.Printf("[!] Error deleting post %d: %s", postID, err)
			http.Error(w, "failed to delete post", http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/posts.html", http.StatusSeeOther)
	}

	adminPostsRouter := func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/admin/posts/")
		parts := strings.Split(strings.Trim(trimmed, "/"), "/")
		if len(parts) != 2 {
			http.NotFound(w, r)
			return
		}

		id, err := strconv.Atoi(parts[0])
		if err != nil {
			http.NotFound(w, r)
			return
		}

		switch parts[1] {
		case "edit":
			if r.Method == http.MethodGet {
				showEditPost(w, r, id)
				return
			}
			updatePostHandler(w, r, id)
		case "delete":
			deletePostHandler(w, r, id)
		default:
			http.NotFound(w, r)
		}
	}

	vidoesTempl := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)

		posts, err := dbStore.GetPosts()
		if err != nil {
			http.Error(w, "failed to load posts", http.StatusInternalServerError)
			return
		}
		videos, err := dbStore.GetVideos()
		if err != nil {
			http.Error(w, "failed to load videos", http.StatusInternalServerError)
			return
		}

		data := PageData{
			Posts:      posts,
			Videos:     videos,
			Committees: committees,
			IsAuth:     auth,
			IsAdmin:    isAdmin,
		}
		tmpl := template.Must(template.ParseFiles("view/videos.html", "view/partials/nav.html"))
		_ = tmpl.Execute(w, data)
	}

	adminHubPage := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)
		if !auth || !isAdmin {
			http.Error(w, "admin privileges required", http.StatusForbidden)
			return
		}

		userID, _ := sessionUserID(session)
		username := sessionUsername(session)

		filter := taskFilterFromRequest(r)

		adminView, err := loadAdminCollabData(dbStore, userID, filter)
		if err != nil {
			log.Printf("[!] failed to assemble admin workspace: %s", err)
			http.Error(w, "failed to load admin workspace", http.StatusInternalServerError)
			return
		}

		adminView.Messages = ensureSystemChatMessage(adminView.Messages, adminChatSystemMessage)

		data := PageData{
			Committees:      committees,
			IsAuth:          auth,
			IsAdmin:         isAdmin,
			AdminHub:        adminView,
			CurrentUserID:   userID,
			CurrentUserName: username,
		}

		tmpl, err := parseAdminHubTemplates()
		if err != nil {
			log.Printf("[!] error loading admin hub templates: %s", err)
			http.Error(w, "template error", http.StatusInternalServerError)
			return
		}
		if err := tmpl.ExecuteTemplate(w, "hub.html", data); err != nil {
			log.Printf("[!] error rendering admin hub: %s", err)
		}
	}

	adminHubChatFragment := func(w http.ResponseWriter, r *http.Request) {
		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		filter := taskFilterFromRequest(r)
		if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_chat_section", adminChatSystemMessage); err != nil {
			log.Printf("[!] failed to render admin chat fragment: %s", err)
			http.Error(w, "failed to refresh chat", http.StatusInternalServerError)
		}
	}

	adminHubTasksFragment := func(w http.ResponseWriter, r *http.Request) {
		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		filter := taskFilterFromRequest(r)
		if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_tasks_section", ""); err != nil {
			log.Printf("[!] failed to render admin tasks fragment: %s", err)
			http.Error(w, "failed to refresh tasks", http.StatusInternalServerError)
		}
	}

	adminChatEvents := func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := adminContext(w, r); !ok {
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		client := adminEventHub.Register()
		defer adminEventHub.Unregister(client)

		initial := formatSSEvent(adminSSEEventHeartbeat, "ready")
		if _, err := w.Write([]byte(initial)); err != nil {
			return
		}
		flusher.Flush()

		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()

		ctx := r.Context()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-client:
				if !ok {
					return
				}
				if _, err := w.Write([]byte(msg)); err != nil {
					return
				}
				flusher.Flush()
			case <-ticker.C:
				heartbeat := formatSSEvent(adminSSEEventHeartbeat, fmt.Sprintf("%d", time.Now().Unix()))
				if _, err := w.Write([]byte(heartbeat)); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}

	legacyPage := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)

		data := PageData{
			Committees: committees,
			IsAuth:     auth,
			IsAdmin:    isAdmin,
		}

		tmpl := template.Must(template.ParseFiles("view/legacy.html", "view/partials/nav.html"))
		if err := tmpl.Execute(w, data); err != nil {
			log.Printf("[!] Error rendering legacy page: %s", err)
		}
	}

	createVideos := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)

		posts, err := dbStore.GetPosts()
		if err != nil {
			http.Error(w, "failed to load posts", http.StatusInternalServerError)
			return
		}
		videos, err := dbStore.GetVideos()
		if err != nil {
			http.Error(w, "failed to load videos", http.StatusInternalServerError)
			return
		}

		data := PageData{
			Posts:      posts,
			Videos:     videos,
			Committees: committees,
			IsAuth:     auth,
			IsAdmin:    isAdmin,
		}
		tmpl := template.Must(template.ParseFiles("view/create-videos.html", "view/partials/nav.html"))
		_ = tmpl.Execute(w, data)
	}

	addVideos := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		title := r.PostFormValue("video-title")
		url := r.PostFormValue("url")
		image := r.PostFormValue("image")

		if title == "" || url == "" || image == "" {
			http.Error(w, "missing fields", http.StatusBadRequest)
			return
		}

		NewVideo := Video{
			Title: title,
			URL:   url,
			Image: image,
		}

		if err := dbStore.CreateVideo(NewVideo); err != nil {
			log.Printf("[!] Error saving video: %s", err)
			http.Error(w, "failed to save data", http.StatusInternalServerError)
			return
		}
		w.Header().Set("HX-Redirect", "/videos.html")
		w.WriteHeader(http.StatusCreated)

	}

	showEditVideo := func(w http.ResponseWriter, r *http.Request, videoID int) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)

		video, err := dbStore.GetVideo(videoID)
		if err != nil {
			http.Error(w, "video not found", http.StatusNotFound)
			return
		}

		data := PageData{
			IsAuth:     auth,
			IsAdmin:    isAdmin,
			EditVideo:  &video,
			Committees: committees,
		}

		tmpl := template.Must(template.ParseFiles("view/edit-video.html", "view/partials/nav.html"))
		_ = tmpl.Execute(w, data)
	}

	updateVideoHandler := func(w http.ResponseWriter, r *http.Request, videoID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		title := strings.TrimSpace(r.PostFormValue("video-title"))
		url := strings.TrimSpace(r.PostFormValue("url"))
		image := strings.TrimSpace(r.PostFormValue("image"))

		if title == "" || url == "" || image == "" {
			http.Error(w, "missing fields", http.StatusBadRequest)
			return
		}

		video, err := dbStore.GetVideo(videoID)
		if err != nil {
			http.Error(w, "video not found", http.StatusNotFound)
			return
		}

		video.Title = title
		video.URL = url
		video.Image = image

		if err := dbStore.UpdateVideo(video); err != nil {
			log.Printf("[!] Error updating video %d: %s", videoID, err)
			http.Error(w, "failed to update video", http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/videos.html", http.StatusSeeOther)
	}

	deleteVideoHandler := func(w http.ResponseWriter, r *http.Request, videoID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		if err := dbStore.DeleteVideo(videoID); err != nil {
			log.Printf("[!] Error deleting video %d: %s", videoID, err)
			http.Error(w, "failed to delete video", http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/videos.html", http.StatusSeeOther)
	}

	createChatMessage := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		message := strings.TrimSpace(r.PostFormValue("message"))
		if message == "" {
			http.Error(w, "message cannot be empty", http.StatusBadRequest)
			return
		}
		message = clampText(message, maxChatMessageLength)

		if err := dbStore.CreateChatMessage(userID, message); err != nil {
			log.Printf("[!] failed to persist chat message: %s", err)
			http.Error(w, "failed to save message", http.StatusInternalServerError)
			return
		}

		broadcastAdminEvent(adminSSEEventChat)

		if isHTMXRequest(r) {
			filter := taskFilterFromRequest(r)
			if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_chat_section", adminChatSystemMessage); err != nil {
				log.Printf("[!] failed to render chat fragment after post: %s", err)
				http.Error(w, "failed to refresh chat", http.StatusInternalServerError)
			}
			return
		}

		redirectAdminHub(w, r)
	}

	deleteChatMessage := func(w http.ResponseWriter, r *http.Request, messageID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		if err := dbStore.DeleteChatMessage(messageID); err != nil {
			log.Printf("[!] failed to delete chat message %d: %s", messageID, err)
			http.Error(w, "failed to delete message", http.StatusInternalServerError)
			return
		}

		broadcastAdminEvent(adminSSEEventChat)

		if isHTMXRequest(r) {
			filter := taskFilterFromRequest(r)
			if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_chat_section", adminChatSystemMessage); err != nil {
				log.Printf("[!] failed to render chat fragment after delete: %s", err)
				http.Error(w, "failed to refresh chat", http.StatusInternalServerError)
			}
			return
		}

		redirectAdminHub(w, r)
	}

	createChatTask := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		title := strings.TrimSpace(r.PostFormValue("title"))
		if title == "" {
			http.Error(w, "task title required", http.StatusBadRequest)
			return
		}
		title = clampText(title, maxTaskTitleLength)

		description := clampText(strings.TrimSpace(r.PostFormValue("description")), maxTaskDescriptionLength)

		status := strings.TrimSpace(r.PostFormValue("status"))
		if status == "" {
			status = "todo"
		}
		if _, ok := validTaskStatuses[status]; !ok {
			http.Error(w, "invalid task status", http.StatusBadRequest)
			return
		}

		priority := strings.TrimSpace(r.PostFormValue("priority"))
		if priority == "" {
			priority = "medium"
		}
		if _, ok := validTaskPriorities[priority]; !ok {
			http.Error(w, "invalid task priority", http.StatusBadRequest)
			return
		}

		dueDate := strings.TrimSpace(r.PostFormValue("due_date"))
		if dueDate != "" {
			parsed, err := time.Parse("2006-01-02", dueDate)
			if err != nil {
				http.Error(w, "invalid due date", http.StatusBadRequest)
				return
			}
			dueDate = parsed.Format("2006-01-02")
		}

		var assignedTo *int
		assigneeRaw := strings.TrimSpace(r.PostFormValue("assigned_to"))
		if assigneeRaw != "" {
			assigneeID, err := strconv.Atoi(assigneeRaw)
			if err != nil || assigneeID <= 0 {
				http.Error(w, "invalid assignee", http.StatusBadRequest)
				return
			}
			assignedTo = &assigneeID
		}

		if _, err := dbStore.CreateChatTask(title, description, status, priority, dueDate, userID, assignedTo); err != nil {
			log.Printf("[!] failed to create admin task: %s", err)
			http.Error(w, "failed to create task", http.StatusInternalServerError)
			return
		}

		broadcastAdminEvent(adminSSEEventTasks)

		if isHTMXRequest(r) {
			filter := taskFilterFromRequest(r)
			if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_tasks_section", ""); err != nil {
				log.Printf("[!] failed to render tasks fragment after create: %s", err)
				http.Error(w, "failed to refresh tasks", http.StatusInternalServerError)
			}
			return
		}

		redirectAdminHub(w, r)
	}

	updateTaskStatus := func(w http.ResponseWriter, r *http.Request, taskID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		status := strings.TrimSpace(r.PostFormValue("status"))
		if _, ok := validTaskStatuses[status]; !ok {
			http.Error(w, "invalid task status", http.StatusBadRequest)
			return
		}

		if err := dbStore.UpdateChatTaskStatus(taskID, status); err != nil {
			log.Printf("[!] failed to update task %d status: %s", taskID, err)
			http.Error(w, "failed to update status", http.StatusInternalServerError)
			return
		}

		broadcastAdminEvent(adminSSEEventTasks)

		if isHTMXRequest(r) {
			filter := taskFilterFromRequest(r)
			if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_tasks_section", ""); err != nil {
				log.Printf("[!] failed to render tasks fragment after status change: %s", err)
				http.Error(w, "failed to refresh tasks", http.StatusInternalServerError)
			}
			return
		}

		redirectAdminHub(w, r)
	}

	updateTaskAssignment := func(w http.ResponseWriter, r *http.Request, taskID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		var assignedTo *int
		assigneeRaw := strings.TrimSpace(r.PostFormValue("assigned_to"))
		if assigneeRaw != "" {
			assigneeID, err := strconv.Atoi(assigneeRaw)
			if err != nil || assigneeID <= 0 {
				http.Error(w, "invalid assignee", http.StatusBadRequest)
				return
			}
			assignedTo = &assigneeID
		}

		if err := dbStore.UpdateChatTaskAssignment(taskID, assignedTo); err != nil {
			log.Printf("[!] failed to update task %d assignment: %s", taskID, err)
			http.Error(w, "failed to update assignment", http.StatusInternalServerError)
			return
		}

		broadcastAdminEvent(adminSSEEventTasks)

		if isHTMXRequest(r) {
			filter := taskFilterFromRequest(r)
			if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_tasks_section", ""); err != nil {
				log.Printf("[!] failed to render tasks fragment after assignment: %s", err)
				http.Error(w, "failed to refresh tasks", http.StatusInternalServerError)
			}
			return
		}

		redirectAdminHub(w, r)
	}

	addTaskTodo := func(w http.ResponseWriter, r *http.Request, taskID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		label := strings.TrimSpace(r.PostFormValue("label"))
		if label == "" {
			http.Error(w, "todo label required", http.StatusBadRequest)
			return
		}
		label = clampText(label, maxTodoLabelLength)

		if err := dbStore.AddChatTaskItem(taskID, label); err != nil {
			log.Printf("[!] failed to append todo to task %d: %s", taskID, err)
			http.Error(w, "failed to add todo", http.StatusInternalServerError)
			return
		}

		broadcastAdminEvent(adminSSEEventTasks)

		if isHTMXRequest(r) {
			filter := taskFilterFromRequest(r)
			if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_tasks_section", ""); err != nil {
				log.Printf("[!] failed to render tasks fragment after adding todo: %s", err)
				http.Error(w, "failed to refresh tasks", http.StatusInternalServerError)
			}
			return
		}

		redirectAdminHub(w, r)
	}

	deleteTask := func(w http.ResponseWriter, r *http.Request, taskID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		if err := dbStore.DeleteChatTask(taskID); err != nil {
			log.Printf("[!] failed to delete task %d: %s", taskID, err)
			http.Error(w, "failed to delete task", http.StatusInternalServerError)
			return
		}

		broadcastAdminEvent(adminSSEEventTasks)

		if isHTMXRequest(r) {
			filter := taskFilterFromRequest(r)
			if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_tasks_section", ""); err != nil {
				log.Printf("[!] failed to render tasks fragment after delete: %s", err)
				http.Error(w, "failed to refresh tasks", http.StatusInternalServerError)
			}
			return
		}

		redirectAdminHub(w, r)
	}

	toggleTodo := func(w http.ResponseWriter, r *http.Request, todoID int) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		session, userID, ok := adminContext(w, r)
		if !ok {
			return
		}

		flag := strings.TrimSpace(r.PostFormValue("is_done"))
		markDone := flag == "1" || strings.EqualFold(flag, "true") || strings.EqualFold(flag, "on")

		if err := dbStore.ToggleChatTaskItem(todoID, markDone); err != nil {
			log.Printf("[!] failed to toggle todo %d: %s", todoID, err)
			http.Error(w, "failed to update todo", http.StatusInternalServerError)
			return
		}

		broadcastAdminEvent(adminSSEEventTasks)

		if isHTMXRequest(r) {
			filter := taskFilterFromRequest(r)
			if err := renderAdminHubFragment(w, dbStore, session, userID, filter, "admin_tasks_section", ""); err != nil {
				log.Printf("[!] failed to render tasks fragment after toggling todo: %s", err)
				http.Error(w, "failed to refresh tasks", http.StatusInternalServerError)
			}
			return
		}

		redirectAdminHub(w, r)
	}

	chatMessagesRouter := func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/admin/chat/messages/")
		trimmed = strings.Trim(trimmed, "/")
		if trimmed == "" {
			createChatMessage(w, r)
			return
		}

		parts := strings.Split(trimmed, "/")
		if len(parts) != 2 || parts[1] != "delete" {
			http.NotFound(w, r)
			return
		}

		messageID, err := strconv.Atoi(parts[0])
		if err != nil || messageID <= 0 {
			http.NotFound(w, r)
			return
		}

		deleteChatMessage(w, r, messageID)
	}

	chatTasksRouter := func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/admin/chat/tasks/")
		trimmed = strings.Trim(trimmed, "/")
		if trimmed == "" {
			createChatTask(w, r)
			return
		}

		parts := strings.Split(trimmed, "/")
		if len(parts) < 2 {
			http.NotFound(w, r)
			return
		}

		taskID, err := strconv.Atoi(parts[0])
		if err != nil || taskID <= 0 {
			http.NotFound(w, r)
			return
		}

		action := parts[1]
		switch action {
		case "status":
			updateTaskStatus(w, r, taskID)
		case "assignment":
			updateTaskAssignment(w, r, taskID)
		case "todos":
			if len(parts) == 2 {
				addTaskTodo(w, r, taskID)
				return
			}
			http.NotFound(w, r)
		case "delete":
			deleteTask(w, r, taskID)
		default:
			http.NotFound(w, r)
		}
	}

	chatTodosRouter := func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/admin/chat/todos/")
		trimmed = strings.Trim(trimmed, "/")
		if trimmed == "" {
			http.NotFound(w, r)
			return
		}

		parts := strings.Split(trimmed, "/")
		if len(parts) != 2 || parts[1] != "toggle" {
			http.NotFound(w, r)
			return
		}

		todoID, err := strconv.Atoi(parts[0])
		if err != nil || todoID <= 0 {
			http.NotFound(w, r)
			return
		}

		toggleTodo(w, r, todoID)
	}

	adminVideosRouter := func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/admin/videos/")
		parts := strings.Split(strings.Trim(trimmed, "/"), "/")
		if len(parts) != 2 {
			http.NotFound(w, r)
			return
		}

		id, err := strconv.Atoi(parts[0])
		if err != nil {
			http.NotFound(w, r)
			return
		}

		switch parts[1] {
		case "edit":
			if r.Method == http.MethodGet {
				showEditVideo(w, r, id)
				return
			}
			updateVideoHandler(w, r, id)
		case "delete":
			deleteVideoHandler(w, r, id)
		default:
			http.NotFound(w, r)
		}
	}

	loginPage := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)
		data := PageData{IsAuth: auth, IsAdmin: isAdmin, Committees: committees}

		tmpl := template.Must(template.ParseFiles("view/login.html", "view/partials/nav.html"))
		_ = tmpl.Execute(w, data)
	}

	signupPage := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)
		data := PageData{IsAuth: auth, IsAdmin: isAdmin, Committees: committees}

		tmpl := template.Must(template.ParseFiles("view/register.html", "view/partials/nav.html"))
		_ = tmpl.Execute(w, data)
	}

	committeePage := func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)

		slug := strings.TrimPrefix(r.URL.Path, "/committees/")
		slug = strings.TrimSpace(slug)
		slug = strings.TrimSuffix(slug, "/")
		committee, ok := committeeByKey(slug)
		if !ok {
			http.NotFound(w, r)
			return
		}

		posts, err := dbStore.GetPosts()
		if err != nil {
			http.Error(w, "failed to load posts", http.StatusInternalServerError)
			return
		}

		allPosts := posts["Posts"]
		filteredPosts := filterPostsByCommittee(allPosts, committee.Key)
		committeeCopy := committee

		data := PageData{
			Posts:            posts,
			Committees:       committees,
			CommitteePosts:   filteredPosts,
			CurrentCommittee: &committeeCopy,
			IsAuth:           auth,
			IsAdmin:          isAdmin,
		}

		tmpl := template.Must(template.ParseFiles("view/committees/committee.html", "view/partials/nav.html"))
		if err := tmpl.Execute(w, data); err != nil {
			log.Printf("[!] Error rendering committee page %s: %s", committee.Key, err)
		}
	}

	// serve union assets (logo, media)
	assestsHandler := http.StripPrefix("/assests/", http.FileServer(http.Dir("assests")))
	http.Handle("/assests/", assestsHandler)

	http.Handle("/posts.html", authMiddleware(http.HandlerFunc(postsTempl)))
	http.Handle("/create-posts.html", adminMiddleware(http.HandlerFunc(createPosts)))
	http.Handle("/create-posts/", adminMiddleware(http.HandlerFunc(addPosts)))
	http.Handle("/videos.html", authMiddleware(http.HandlerFunc(vidoesTempl)))
	http.Handle("/create-videos.html", adminMiddleware(http.HandlerFunc(createVideos)))
	http.Handle("/create-videos/", adminMiddleware(http.HandlerFunc(addVideos)))
	http.Handle("/admin/hub", adminMiddleware(http.HandlerFunc(adminHubPage)))
	http.Handle("/admin/hub/fragment/chat", adminMiddleware(http.HandlerFunc(adminHubChatFragment)))
	http.Handle("/admin/hub/fragment/tasks", adminMiddleware(http.HandlerFunc(adminHubTasksFragment)))
	http.Handle("/admin/chat/events", adminMiddleware(http.HandlerFunc(adminChatEvents)))
	http.Handle("/admin/chat/messages/", adminMiddleware(http.HandlerFunc(chatMessagesRouter)))
	http.Handle("/admin/chat/tasks/", adminMiddleware(http.HandlerFunc(chatTasksRouter)))
	http.Handle("/admin/chat/todos/", adminMiddleware(http.HandlerFunc(chatTodosRouter)))
	http.Handle("/admin/posts/", adminMiddleware(http.HandlerFunc(adminPostsRouter)))
	http.Handle("/admin/videos/", adminMiddleware(http.HandlerFunc(adminVideosRouter)))
	http.Handle("/committees/", http.HandlerFunc(committeePage))
	http.HandleFunc("/legacy.html", legacyPage)

	http.HandleFunc("/", templ)
	http.HandleFunc("/login.html", loginPage)
	http.HandleFunc("/register.html", signupPage)
	http.HandleFunc("/login/", login)
	http.HandleFunc("/logout/", logout)
	http.HandleFunc("/signup/", signup)

	log.Println("[*] Server started at port 42069..........")
	log.Fatal(http.ListenAndServe("0.0.0.0:42069", nil))
}

func sessionAuthInfo(session *sessions.Session) (bool, bool) {
	auth, _ := session.Values["authenticated"].(bool)
	isAdmin, _ := session.Values["is_admin"].(bool)
	if !auth {
		isAdmin = false
	}
	return auth, isAdmin
}

func sessionUserID(session *sessions.Session) (int, bool) {
	if session == nil {
		return 0, false
	}
	raw, exists := session.Values["user_id"]
	if !exists {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	default:
		return 0, false
	}
}

func sessionUsername(session *sessions.Session) string {
	if session == nil {
		return ""
	}
	if username, ok := session.Values["username"].(string); ok {
		return username
	}
	return ""
}

func isHTMXRequest(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("HX-Request"), "true")
}

func taskFilterFromValues(values url.Values) TaskFilter {
	if values == nil {
		return TaskFilter{}
	}
	return TaskFilter{
		Status:   values.Get("status"),
		Priority: values.Get("priority"),
		Query:    values.Get("q"),
	}
}

func taskFilterFromRequest(r *http.Request) TaskFilter {
	if err := r.ParseForm(); err == nil {
		if r.Form.Has("status") || r.Form.Has("priority") || r.Form.Has("q") {
			return taskFilterFromValues(r.Form)
		}
	}
	if current := r.Header.Get("HX-Current-URL"); current != "" {
		if parsed, err := url.Parse(current); err == nil {
			return taskFilterFromValues(parsed.Query())
		}
	}
	return taskFilterFromValues(r.URL.Query())
}

func renderAdminHubFragment(w http.ResponseWriter, dbStore *DBStore, session *sessions.Session, userID int, filter TaskFilter, templateName string, systemMessage string) error {
	adminView, err := loadAdminCollabData(dbStore, userID, filter)
	if err != nil {
		return err
	}
	if systemMessage != "" {
		adminView.Messages = ensureSystemChatMessage(adminView.Messages, systemMessage)
	}

	auth, isAdmin := sessionAuthInfo(session)
	data := PageData{
		IsAuth:          auth,
		IsAdmin:         isAdmin,
		AdminHub:        adminView,
		CurrentUserID:   userID,
		CurrentUserName: sessionUsername(session),
	}

	tmpl, err := parseAdminHubTemplates()
	if err != nil {
		return err
	}

	w.Header().Set("Cache-Control", "no-store")
	return tmpl.ExecuteTemplate(w, templateName, data)
}

func sanitizeTaskFilter(filter TaskFilter) TaskFilter {
	filter.Status = strings.TrimSpace(strings.ToLower(filter.Status))
	if filter.Status != "" {
		if _, ok := validTaskStatuses[filter.Status]; !ok {
			filter.Status = ""
		}
	}

	filter.Priority = strings.TrimSpace(strings.ToLower(filter.Priority))
	if filter.Priority != "" {
		if _, ok := validTaskPriorities[filter.Priority]; !ok {
			filter.Priority = ""
		}
	}

	filter.Query = strings.TrimSpace(filter.Query)
	return filter
}

func matchesTaskFilter(task ChatTask, filter TaskFilter) bool {
	if filter.Status != "" && task.Status != filter.Status {
		return false
	}
	if filter.Priority != "" && task.Priority != filter.Priority {
		return false
	}
	if filter.Query != "" {
		needle := strings.ToLower(filter.Query)
		if !strings.Contains(strings.ToLower(task.Title), needle) &&
			!strings.Contains(strings.ToLower(task.Description), needle) &&
			!strings.Contains(strings.ToLower(task.AssignedToName), needle) {
			return false
		}
	}
	return true
}

func ensureSystemChatMessage(messages []ChatMessage, body string) []ChatMessage {
	trimmedBody := strings.TrimSpace(body)
	if trimmedBody == "" {
		return messages
	}
	if len(messages) > 0 {
		first := messages[0]
		if first.AuthorID == 0 && strings.EqualFold(strings.TrimSpace(first.AuthorName), "system") && strings.TrimSpace(first.Body) == trimmedBody {
			return messages
		}
	}
	systemMessage := ChatMessage{
		ID:         0,
		AuthorID:   0,
		AuthorName: "System",
		Body:       trimmedBody,
		CreatedAt:  time.Now(),
	}
	return append([]ChatMessage{systemMessage}, messages...)
}

func redirectAdminHub(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("HX-Redirect", "/admin/hub")
	http.Redirect(w, r, "/admin/hub", http.StatusSeeOther)
}

func adminContext(w http.ResponseWriter, r *http.Request) (*sessions.Session, int, bool) {
	session, err := store.Get(r, "auth-session")
	if err != nil {
		http.Error(w, "Session error", http.StatusInternalServerError)
		return nil, 0, false
	}

	auth, isAdmin := sessionAuthInfo(session)
	if !auth {
		w.Header().Set("HX-Redirect", "/login.html")
		http.Redirect(w, r, "/login.html", http.StatusSeeOther)
		return nil, 0, false
	}
	if !isAdmin {
		http.Error(w, "admin privileges required", http.StatusForbidden)
		return nil, 0, false
	}

	userID, ok := sessionUserID(session)
	if !ok || userID == 0 {
		username := sessionUsername(session)
		if globalDBStore != nil && strings.TrimSpace(username) != "" {
			if user, err := globalDBStore.FindUserByUsername(username); err == nil && user.ID > 0 {
				userID = user.ID
				session.Values["user_id"] = userID
				if err := session.Save(r, w); err != nil {
					log.Printf("[!] failed to refresh session user_id: %s", err)
				}
			}
		}
		if userID == 0 {
			http.Error(w, "missing user context", http.StatusUnauthorized)
			return nil, 0, false
		}
	}

	return session, userID, true
}

func optionLabel(options []SelectOption, value, fallback string) string {
	for _, opt := range options {
		if opt.Value == value {
			return opt.Label
		}
	}
	if fallback != "" {
		return fallback
	}
	return value
}

func titleize(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	runes := []rune(value)
	first := strings.ToUpper(string(runes[0]))
	if len(runes) == 1 {
		return first
	}
	return first + string(runes[1:])
}

func countTodos(items []ChatTaskItem) (outstanding int, completed int) {
	for _, item := range items {
		if item.IsDone {
			completed++
		} else {
			outstanding++
		}
	}
	return outstanding, completed
}

func parseDueDate(raw string, status string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := time.Parse("2006-01-02", trimmed)
	if err != nil {
		return trimmed, false
	}
	local := parsed.In(time.Local)
	human := local.Format("02 Jan 2006")
	if status == "done" {
		return human, false
	}
	today := time.Now().In(time.Local).Truncate(24 * time.Hour)
	return human, local.Before(today)
}

func clampText(value string, maxChars int) string {
	if maxChars <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= maxChars {
		return value
	}
	return string(runes[:maxChars])
}

func authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		authStatus, ok := session.Values["authenticated"].(bool)
		if !ok || !authStatus {
			w.Header().Set("HX-Redirect", "/login.html")
			http.Redirect(w, r, "/login.html", http.StatusSeeOther)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func adminMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session, err := store.Get(r, "auth-session")
		if err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}

		auth, isAdmin := sessionAuthInfo(session)
		if !auth {
			w.Header().Set("HX-Redirect", "/login.html")
			http.Redirect(w, r, "/login.html", http.StatusSeeOther)
			return
		}

		if !isAdmin {
			http.Error(w, "admin privileges required", http.StatusForbidden)
			return
		}

		next.ServeHTTP(w, r)
	})
}
