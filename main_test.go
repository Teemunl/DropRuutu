package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFileServer(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "fileserver_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	uploadDir = tempDir

	mux := http.NewServeMux()
	mux.HandleFunc("GET /css/style.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(styleCSS)
	})
	mux.HandleFunc("GET /", handleIndex)
	mux.HandleFunc("GET /api/folder", handleAPIFolder)
	mux.HandleFunc("POST /folder", handleCreateFolder)
	mux.HandleFunc("POST /upload", handleUpload)
	mux.HandleFunc("GET /download/{path...}", handleDownloadFile)
	mux.HandleFunc("GET /download-folder/{folder...}", handleDownloadFolderZip)
	mux.HandleFunc("POST /delete", handleDelete)
	mux.HandleFunc("POST /move", handleMove)

	server := httptest.NewServer(mux)
	defer server.Close()

	// 1. Test index page
	t.Run("GET /", func(t *testing.T) {
		resp, err := http.Get(server.URL + "/")
		if err != nil {
			t.Fatalf("Failed to GET /: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected 200, got %d", resp.StatusCode)
		}
	})

	// 2. Test CSS endpoint
	t.Run("GET /css/style.css", func(t *testing.T) {
		resp, err := http.Get(server.URL + "/css/style.css")
		if err != nil {
			t.Fatalf("Failed to GET CSS: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected 200, got %d", resp.StatusCode)
		}
		if resp.Header.Get("Content-Type") != "text/css; charset=utf-8" {
			t.Errorf("Unexpected Content-Type: %s", resp.Header.Get("Content-Type"))
		}
	})

	// 3. Test Create Folder
	t.Run("POST /folder", func(t *testing.T) {
		resp, err := http.PostForm(server.URL+"/folder", map[string][]string{
			"name": {"documents"},
		})
		if err != nil {
			t.Fatalf("Failed to create folder: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusSeeOther {
			t.Errorf("Expected 200 or 303, got %d", resp.StatusCode)
		}

		if _, err := os.Stat(filepath.Join(tempDir, "documents")); os.IsNotExist(err) {
			t.Errorf("Folder 'documents' was not created on disk")
		}
	})

	// 4. Test File Upload into subfolder
	t.Run("POST /upload", func(t *testing.T) {
		body := &bytes.Buffer{}
		writer := multipart.NewWriter(body)

		if err := writer.WriteField("folder", "documents"); err != nil {
			t.Fatalf("Failed to write folder field: %v", err)
		}

		part, err := writer.CreateFormFile("file", "test.txt")
		if err != nil {
			t.Fatalf("Failed to create form file: %v", err)
		}
		part.Write([]byte("Hello from Go File Server!"))
		writer.Close()

		req, err := http.NewRequest("POST", server.URL+"/upload", body)
		if err != nil {
			t.Fatalf("Failed to build upload req: %v", err)
		}
		req.Header.Set("Content-Type", writer.FormDataContentType())

		client := &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse // don't follow redirect
			},
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Failed to upload: %v", err)
		}
		defer resp.Body.Close()

		uploadedFile := filepath.Join(tempDir, "documents", "test.txt")
		content, err := os.ReadFile(uploadedFile)
		if err != nil {
			t.Fatalf("Uploaded file missing: %v", err)
		}
		if string(content) != "Hello from Go File Server!" {
			t.Errorf("Unexpected file content: %s", string(content))
		}
	})

	// 4b. Test File Upload where 'file' is placed BEFORE 'folder' in multipart payload
	t.Run("POST /upload file before folder field", func(t *testing.T) {
		body := &bytes.Buffer{}
		writer := multipart.NewWriter(body)

		part, err := writer.CreateFormFile("file", "second.txt")
		if err != nil {
			t.Fatalf("Failed to create form file: %v", err)
		}
		part.Write([]byte("Second file content"))

		if err := writer.WriteField("folder", "documents"); err != nil {
			t.Fatalf("Failed to write folder field: %v", err)
		}
		writer.Close()

		req, err := http.NewRequest("POST", server.URL+"/upload", body)
		if err != nil {
			t.Fatalf("Failed to build upload req: %v", err)
		}
		req.Header.Set("Content-Type", writer.FormDataContentType())

		client := &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("Failed to upload: %v", err)
		}
		defer resp.Body.Close()

		uploadedFile := filepath.Join(tempDir, "documents", "second.txt")
		content, err := os.ReadFile(uploadedFile)
		if err != nil {
			t.Fatalf("Uploaded file missing in documents: %v", err)
		}
		if string(content) != "Second file content" {
			t.Errorf("Unexpected file content: %s", string(content))
		}
	})

	// 5. Test API Folder list
	t.Run("GET /api/folder?path=documents", func(t *testing.T) {
		resp, err := http.Get(server.URL + "/api/folder?path=documents")
		if err != nil {
			t.Fatalf("Failed to get folder API: %v", err)
		}
		defer resp.Body.Close()

		var result APIResponse
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			t.Fatalf("Failed to decode JSON: %v", err)
		}

		if len(result.Items) != 2 {
			t.Errorf("Expected 2 items in documents folder, got %+v", result.Items)
		}
	})

	// 6. Test File Download
	t.Run("GET /download/documents/test.txt", func(t *testing.T) {
		resp, err := http.Get(server.URL + "/download/documents/test.txt")
		if err != nil {
			t.Fatalf("Failed to download file: %v", err)
		}
		defer resp.Body.Close()

		bodyBytes, _ := io.ReadAll(resp.Body)
		if string(bodyBytes) != "Hello from Go File Server!" {
			t.Errorf("Downloaded content mismatch: %s", string(bodyBytes))
		}
	})

	// 7. Test Streaming ZIP download of folder
	t.Run("GET /download-folder/documents", func(t *testing.T) {
		resp, err := http.Get(server.URL + "/download-folder/documents")
		if err != nil {
			t.Fatalf("Failed to download folder zip: %v", err)
		}
		defer resp.Body.Close()

		zipBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("Failed to read zip: %v", err)
		}

		zipReader, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
		if err != nil {
			t.Fatalf("Invalid zip response: %v", err)
		}

		found := false
		for _, f := range zipReader.File {
			if filepath.Base(f.Name) == "test.txt" {
				found = true
				rc, _ := f.Open()
				b, _ := io.ReadAll(rc)
				rc.Close()
				if string(b) != "Hello from Go File Server!" {
					t.Errorf("Zip file content mismatch: %s", string(b))
				}
			}
		}
		if !found {
			t.Errorf("test.txt was not found inside the generated zip")
		}
	})

	// 8. Test Delete
	t.Run("POST /delete", func(t *testing.T) {
		client := &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		resp, err := client.PostForm(server.URL+"/delete", map[string][]string{
			"target": {"documents/test.txt"},
		})
		if err != nil {
			t.Fatalf("Failed to delete: %v", err)
		}
		defer resp.Body.Close()

		if _, err := os.Stat(filepath.Join(tempDir, "documents", "test.txt")); !os.IsNotExist(err) {
			t.Errorf("File was not deleted")
		}
	})

	// 9. Test Move
	t.Run("POST /move", func(t *testing.T) {
		// Create a root file
		rootFile := filepath.Join(tempDir, "root_sample.txt")
		if err := os.WriteFile(rootFile, []byte("Move me!"), 0644); err != nil {
			t.Fatalf("Failed to create sample file: %v", err)
		}

		resp, err := http.PostForm(server.URL+"/move", map[string][]string{
			"source":      {"root_sample.txt"},
			"destination": {"documents"},
		})
		if err != nil {
			t.Fatalf("Failed to post move: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("Expected 200 OK, got %d", resp.StatusCode)
		}

		// Verify old file is gone and new file exists in destination
		if _, err := os.Stat(rootFile); !os.IsNotExist(err) {
			t.Errorf("Source file still exists after move")
		}
		movedFile := filepath.Join(tempDir, "documents", "root_sample.txt")
		content, err := os.ReadFile(movedFile)
		if err != nil {
			t.Fatalf("Moved file does not exist in target: %v", err)
		}
		if string(content) != "Move me!" {
			t.Errorf("Unexpected content: %s", string(content))
		}
	})

	// 10. Security: Verify path traversal attacks are rejected
	t.Run("Security: Path Traversal Rejections", func(t *testing.T) {
		maliciousVectors := []string{
			"../",
			"../../",
			"../../main.go",
			"..\\..\\main.go",
			"/../main.go",
			"\\..\\main.go",
			"C:/Windows/System32",
			"C:Windows",
			"D:/sensitive.txt",
			"\\\\localhost\\c$\\secret.txt",
			"documents/../../../../../../Windows",
			"documents/..//..//main.go",
			"./../main.go",
			"foo/bar/../../../baz",
		}

		for _, path := range maliciousVectors {
			resolved, err := resolveSafe(path)
			if err == nil {
				t.Errorf("Security flaw! Malicious path %q was accepted and resolved to %q", path, resolved)
			}
		}
	})
}

type discardResponseWriter struct {
	header http.Header
	status int
}

func TestHandleDownloadFolderZipCompressionMethod(t *testing.T) {
	tempDir := t.TempDir()
	origUploadDir := uploadDir
	uploadDir = tempDir
	t.Cleanup(func() {
		uploadDir = origUploadDir
	})

	targetDir := filepath.Join(tempDir, "mixed")
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		t.Fatalf("failed to create test dir: %v", err)
	}

	type testCase struct {
		name           string
		content        []byte
		expectedMethod uint16
	}

	cases := []testCase{
		{name: "photo.jpg", content: []byte("fake-jpeg-bytes-0123456789"), expectedMethod: zip.Store},
		{name: "PHOTO_UPPER.JPG", content: []byte("fake-uppercase-jpeg-bytes"), expectedMethod: zip.Store},
		{name: "clip.mp4", content: []byte("fake-mp4-video-stream-payload"), expectedMethod: zip.Store},
		{name: "archive.zip", content: []byte("PK\x03\x04fake-nested-zip"), expectedMethod: zip.Store},
		{name: "notes.txt", content: bytes.Repeat([]byte("compressible text line\n"), 20), expectedMethod: zip.Deflate},
		{name: "README", content: bytes.Repeat([]byte("extensionless file content\n"), 15), expectedMethod: zip.Deflate},
		{name: "empty.jpg", content: []byte{}, expectedMethod: zip.Store},
		{name: "empty.txt", content: []byte{}, expectedMethod: zip.Deflate},
	}

	expectedByName := make(map[string]testCase, len(cases))
	for _, tc := range cases {
		if err := os.WriteFile(filepath.Join(targetDir, tc.name), tc.content, 0644); err != nil {
			t.Fatalf("failed to write %s: %v", tc.name, err)
		}
		expectedByName[tc.name] = tc
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /download-folder/{folder...}", handleDownloadFolderZip)

	req := httptest.NewRequest(http.MethodGet, "/download-folder/mixed", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	zipBytes := rec.Body.Bytes()
	zipReader, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("failed to read zip response: %v", err)
	}

	seen := make(map[string]bool, len(cases))
	for _, f := range zipReader.File {
		base := filepath.Base(f.Name)
		tc, ok := expectedByName[base]
		if !ok {
			t.Errorf("unexpected file in zip: %s", f.Name)
			continue
		}
		seen[base] = true

		if f.Method != tc.expectedMethod {
			t.Errorf("file %s: expected compression method %d, got %d", base, tc.expectedMethod, f.Method)
		}

		rc, err := f.Open()
		if err != nil {
			t.Fatalf("failed to open zip entry %s: %v", f.Name, err)
		}
		gotBytes, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("failed to read zip entry %s: %v", f.Name, err)
		}

		if !bytes.Equal(gotBytes, tc.content) {
			t.Errorf("file %s: extracted content mismatch (got %d bytes, want %d bytes)", base, len(gotBytes), len(tc.content))
		}
	}

	for _, tc := range cases {
		if !seen[tc.name] {
			t.Errorf("expected file %s missing from zip", tc.name)
		}
	}
}

func newDiscardResponseWriter() *discardResponseWriter {
	return &discardResponseWriter{
		header: make(http.Header),
		status: http.StatusOK,
	}
}

func (w *discardResponseWriter) Header() http.Header {
	return w.header
}

func (w *discardResponseWriter) Write(p []byte) (int, error) {
	return io.Discard.Write(p)
}

func (w *discardResponseWriter) WriteHeader(statusCode int) {
	w.status = statusCode
}

func BenchmarkHandleDownloadFolderZipIncompressible(b *testing.B) {
	tempDir := b.TempDir()
	origUploadDir := uploadDir
	uploadDir = tempDir
	b.Cleanup(func() {
		uploadDir = origUploadDir
	})

	mediaDir := filepath.Join(tempDir, "media")
	if err := os.MkdirAll(mediaDir, 0755); err != nil {
		b.Fatalf("failed to create media dir: %v", err)
	}

	const (
		fileCount = 20
		fileSize  = 1 << 20 // 1 MiB
	)

	rng := rand.New(rand.NewSource(42))
	buf := make([]byte, fileSize)
	for i := 0; i < fileCount; i++ {
		if _, err := rng.Read(buf); err != nil {
			b.Fatalf("failed to generate random bytes: %v", err)
		}
		ext := ".jpg"
		if i%2 == 1 {
			ext = ".mp4"
		}
		name := fmt.Sprintf("file_%02d%s", i, ext)
		if err := os.WriteFile(filepath.Join(mediaDir, name), buf, 0644); err != nil {
			b.Fatalf("failed to write %s: %v", name, err)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /download-folder/{folder...}", handleDownloadFolderZip)

	b.SetBytes(fileCount * fileSize)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/download-folder/media", nil)
		w := newDiscardResponseWriter()
		mux.ServeHTTP(w, req)
		if w.status != http.StatusOK {
			b.Fatalf("unexpected status: %d", w.status)
		}
	}
}


