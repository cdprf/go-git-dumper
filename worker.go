package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/objfile"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// Worker interface defines the contract for different types of workers
type Worker interface {
	Init(baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string, forceDownload bool)
	DoTask(task string, baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string) ([]string, error)
}

// DownloadWorker downloads a list of files
type DownloadWorker struct {
	client        *http.Client
	forceDownload bool
}

func (dw *DownloadWorker) Init(baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string, forceDownload bool) {
	transport := &http.Transport{
		MaxIdleConns:        50,
		MaxIdleConnsPerHost: 10,
		MaxConnsPerHost:     10,
		IdleConnTimeout:     90 * time.Second,
	}
	dw.client = &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
	dw.forceDownload = forceDownload
}

func (dw *DownloadWorker) DoTask(task string, baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string) ([]string, error) {
	// Check if file already exists
	outputPath := filepath.Join(outputDir, task)
	if !dw.forceDownload {
		if _, err := os.Stat(outputPath); err == nil {
			fmt.Printf("[-] Already downloaded %s/%s\n", baseURL, task)
			return []string{}, nil
		}
	}

	// Attempt download with retries
	var resp *http.Response
	var err error
	for attempt := 0; attempt < retry; attempt++ {
		resp, err = dw.downloadFile(task, baseURL, headers)
		if err == nil {
			break
		}
		time.Sleep(time.Second * time.Duration(attempt+1)) // Exponential backoff
	}

	if err != nil {
		return []string{}, fmt.Errorf("failed to download after %d attempts: %v", retry, err)
	}

	if resp == nil {
		return []string{}, nil
	}
	defer resp.Body.Close()

	fmt.Printf("[-] Fetching %s/%s [%d]\n", baseURL, task, resp.StatusCode)

	// Verify response
	valid, errorMsg := verifyResponse(resp)
	if !valid {
		return []string{}, fmt.Errorf(errorMsg, baseURL, task)
	}

	// Write file
	// Create output directory if needed (only after successful download)
	err = createIntermediateDirs(outputPath)
	if err != nil {
		return []string{}, fmt.Errorf("failed to create directories: %v", err)
	}

	outFile, err := os.Create(outputPath)
	if err != nil {
		return []string{}, fmt.Errorf("failed to create file: %v", err)
	}
	defer outFile.Close()

	_, err = io.Copy(outFile, resp.Body)
	if err != nil {
		return []string{}, fmt.Errorf("failed to write file: %v", err)
	}

	return []string{}, nil
}

func (dw *DownloadWorker) downloadFile(filePath, baseURL string, headers map[string]string) (*http.Response, error) {
	fullURL := fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), strings.TrimLeft(filePath, "/"))

	req, err := http.NewRequest("GET", fullURL, nil)
	if err != nil {
		return nil, err
	}

	// Add headers
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	return dw.client.Do(req)
}

// RecursiveDownloadWorker downloads a directory recursively
type RecursiveDownloadWorker struct {
	client        *http.Client
	forceDownload bool
}

func (rdw *RecursiveDownloadWorker) Init(baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string, forceDownload bool) {
	transport := &http.Transport{
		MaxIdleConns:        50,
		MaxIdleConnsPerHost: 10,
		MaxConnsPerHost:     10,
		IdleConnTimeout:     90 * time.Second,
	}
	rdw.client = &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
	rdw.forceDownload = forceDownload
}

func (rdw *RecursiveDownloadWorker) DoTask(task string, baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string) ([]string, error) {
	// Check if file already exists
	outputPath := filepath.Join(outputDir, task)
	if !rdw.forceDownload {
		if _, err := os.Stat(outputPath); err == nil {
			fmt.Printf("[-] Already downloaded %s/%s\n", baseURL, task)
			return []string{}, nil
		}
	}

	// Attempt download with retries
	var resp *http.Response
	var err error
	for attempt := 0; attempt < retry; attempt++ {
		resp, err = rdw.downloadFile(task, baseURL, headers)
		if err == nil {
			break
		}
		time.Sleep(time.Second * time.Duration(attempt+1)) // Exponential backoff
	}

	if err != nil {
		return []string{}, fmt.Errorf("failed to download after %d attempts: %v", retry, err)
	}

	if resp == nil {
		return []string{}, nil
	}
	defer resp.Body.Close()

	fmt.Printf("[-] Fetching %s/%s [%d]\n", baseURL, task, resp.StatusCode)

	// Handle redirects to directories
	if resp.StatusCode == 301 || resp.StatusCode == 302 {
		location := resp.Header.Get("Location")
		if strings.HasSuffix(location, task+"/") {
			return []string{task + "/"}, nil
		}
	}

	// If it's a directory index (ends with /)
	if strings.HasSuffix(task, "/") {
		if !isHTMLResponse(resp) {
			return []string{}, fmt.Errorf("expected HTML response for directory index")
		}

		// Parse directory listing
		files, err := rdw.parseDirectoryListing(resp, task)
		if err != nil {
			return []string{}, fmt.Errorf("failed to parse directory listing: %v", err)
		}

		return files, nil
	} else {
		// It's a file, save it
		// Verify response
		valid, errorMsg := verifyResponse(resp)
		if !valid {
			return []string{}, fmt.Errorf(errorMsg, baseURL, task)
		}

		// Write file
		// Create output directory if needed (only after successful download)
		err = createIntermediateDirs(outputPath)
		if err != nil {
			return []string{}, fmt.Errorf("failed to create directories: %v", err)
		}

		outFile, err := os.Create(outputPath)
		if err != nil {
			return []string{}, fmt.Errorf("failed to create file: %v", err)
		}
		defer outFile.Close()

		_, err = io.Copy(outFile, resp.Body)
		if err != nil {
			return []string{}, fmt.Errorf("failed to write file: %v", err)
		}
	}

	return []string{}, nil
}

func (rdw *RecursiveDownloadWorker) downloadFile(filePath, baseURL string, headers map[string]string) (*http.Response, error) {
	fullURL := fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), strings.TrimLeft(filePath, "/"))

	req, err := http.NewRequest("GET", fullURL, nil)
	if err != nil {
		return nil, err
	}

	// Add headers
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	return rdw.client.Do(req)
}

func (rdw *RecursiveDownloadWorker) parseDirectoryListing(resp *http.Response, basePath string) ([]string, error) {
	// Read response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	// Simple HTML parsing to find links
	// Note: This is a simplified version - in practice, you'd want to use an HTML parser
	tasks := []string{}

	content := string(body)

	// Look for href attributes in anchor tags
	start := 0
	for {
		hrefStart := strings.Index(content[start:], `href="`)
		if hrefStart == -1 {
			break
		}
		hrefStart += start + 6 // Move past 'href="'

		hrefEnd := strings.Index(content[hrefStart:], `"`)
		if hrefEnd == -1 {
			break
		}
		hrefEnd += hrefStart

		link := content[hrefStart:hrefEnd]

		// Check if it's a safe path and not an external link
		if isSafePath(link) && !strings.HasPrefix(link, "http") && !strings.HasPrefix(link, "ftp") {
			// Avoid parent directory references
			if link == ".." || strings.Contains(link, "../") {
				start = hrefEnd + 1
				continue
			}

			fullPath := filepath.Join(basePath, link)
			// Normalize the path to remove any .. components
			fullPath = filepath.Clean(fullPath)
			// Ensure it's still under the base path
			if strings.HasPrefix(fullPath, basePath) || basePath == "./" {
				tasks = append(tasks, fullPath)
			}
		}

		start = hrefEnd + 1
	}

	return tasks, nil
}

// FindRefsWorker finds Git references
type FindRefsWorker struct {
	client        *http.Client
	forceDownload bool
}

func (frw *FindRefsWorker) Init(baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string, forceDownload bool) {
	transport := &http.Transport{
		MaxIdleConns:        50,
		MaxIdleConnsPerHost: 10,
		MaxConnsPerHost:     10,
		IdleConnTimeout:     90 * time.Second,
	}
	frw.client = &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
	frw.forceDownload = forceDownload
}

func (frw *FindRefsWorker) DoTask(task string, baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string) ([]string, error) {
	outputPath := filepath.Join(outputDir, task)
	if !frw.forceDownload {
		if stat, err := os.Stat(outputPath); err == nil {
			fmt.Printf("[-] Already downloaded %s/%s\n", baseURL, task)
			// Check if it's a directory, skip silently
			if stat.IsDir() {
				return []string{}, nil
			}
			// Find refs in the existing file
			refs, err := FindRefs(outputPath)
			if err != nil {
				// Just log the error, don't fail the task
				fmt.Printf("Warning: Could not find refs in %s: %v\n", task, err)
				return []string{}, nil
			}
			return refs, nil
		}
	}
	// Attempt download with retries
	var resp *http.Response
	var err error
	for attempt := 0; attempt < retry; attempt++ {
		resp, err = frw.downloadFile(task, baseURL, headers)
		if err == nil {
			break
		}
		time.Sleep(time.Second * time.Duration(attempt+1)) // Exponential backoff
	}

	if err != nil {
		return []string{}, fmt.Errorf("failed to download after %d attempts: %v", retry, err)
	}

	if resp == nil {
		return []string{}, nil
	}
	defer resp.Body.Close()

	fmt.Printf("[-] Fetching %s/%s [%d]\n", baseURL, task, resp.StatusCode)

	// Verify response
	valid, errorMsg := verifyResponse(resp)
	if !valid {
		return []string{}, fmt.Errorf(errorMsg, baseURL, task)
	}

	// Read response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return []string{}, fmt.Errorf("failed to read response: %v", err)
	}

	// Write file
	// Create output directory if needed (only after successful download)
	err = createIntermediateDirs(outputPath)
	if err != nil {
		return []string{}, fmt.Errorf("failed to create directories: %v", err)
	}

	// Write file
	err = os.WriteFile(outputPath, body, 0644)
	if err != nil {
		return []string{}, fmt.Errorf("failed to write file: %v", err)
	}

	// Find refs in the downloaded content
	// Check if it's a directory, skip silently
	if stat, err := os.Stat(outputPath); err == nil && stat.IsDir() {
		return []string{}, nil
	}

	refs, err := FindRefs(outputPath)
	if err != nil {
		// Just log the error, don't fail the task
		fmt.Printf("Warning: Could not find refs in %s: %v\n", task, err)
		return []string{}, nil
	}

	return refs, nil
}

func (frw *FindRefsWorker) downloadFile(filePath, baseURL string, headers map[string]string) (*http.Response, error) {
	fullURL := fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), strings.TrimLeft(filePath, "/"))

	req, err := http.NewRequest("GET", fullURL, nil)
	if err != nil {
		return nil, err
	}

	// Add headers
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	return frw.client.Do(req)
}

// FindObjectsWorker finds Git objects
type FindObjectsWorker struct {
	client        *http.Client
	forceDownload bool
}

func (fow *FindObjectsWorker) Init(baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string, forceDownload bool) {
	transport := &http.Transport{
		MaxIdleConns:        50,
		MaxIdleConnsPerHost: 10,
		MaxConnsPerHost:     10,
		IdleConnTimeout:     90 * time.Second,
	}
	fow.client = &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
	fow.forceDownload = forceDownload
}

func (fow *FindObjectsWorker) DoTask(task string, baseURL, outputDir string, retry int, timeout time.Duration, headers map[string]string) ([]string, error) {
	// Format the object path: .git/objects/ab/cdef123456...
	objPath := fmt.Sprintf(".git/objects/%s/%s", task[:2], task[2:])

	// Check if file already exists
	outputPath := filepath.Join(outputDir, objPath)
	if !fow.forceDownload {
		if _, err := os.Stat(outputPath); err == nil {
			fmt.Printf("[-] Already downloaded %s/%s\n", baseURL, objPath)
			// Parse object file to find other objects from existing file
			refs, err := extractRefsFromObject(outputPath)
			if err != nil {
				// Just log the error, don't fail the task
				fmt.Printf("Warning: Could not extract refs from existing object %s: %v\n", objPath, err)
				return []string{}, nil
			}
			return refs, nil
		}
	}
	// File doesn't exist or force download is enabled, proceed with download
	// Attempt download with retries
	var resp *http.Response
	var err error
	for attempt := 0; attempt < retry; attempt++ {
		resp, err = fow.downloadFile(objPath, baseURL, headers)
		if err == nil {
			break
		}
		time.Sleep(time.Second * time.Duration(attempt+1)) // Exponential backoff
	}

	if err != nil {
		return []string{}, fmt.Errorf("failed to download after %d attempts: %v", retry, err)
	}

	if resp == nil {
		return []string{}, nil
	}
	defer resp.Body.Close()

	fmt.Printf("[-] Fetching %s/%s [%d]\n", baseURL, objPath, resp.StatusCode)

	// Verify response
	valid, errorMsg := verifyResponse(resp)
	if !valid {
		return []string{}, fmt.Errorf(errorMsg, baseURL, objPath)
	}

	// Write file
	// Create output directory if needed (only after successful download)
	err = createIntermediateDirs(outputPath)
	if err != nil {
		return []string{}, fmt.Errorf("failed to create directories: %v", err)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return []string{}, fmt.Errorf("failed to read response body: %v", err)
	}

	err = os.WriteFile(outputPath, body, 0644)
	if err != nil {
		return []string{}, fmt.Errorf("failed to write file: %v", err)
	}

	// Parse object file to find other objects
	return extractRefsFromObject(outputPath)
}

func extractRefsFromObject(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r, err := objfile.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer r.Close()

	t, size, err := r.Header()
	if err != nil {
		return nil, err
	}

	obj := &plumbing.MemoryObject{}
	obj.SetType(t)
	obj.SetSize(size)
	if _, err = io.Copy(obj, r); err != nil {
		return nil, err
	}

	var refs []string
	if t == plumbing.TreeObject {
		tree := &object.Tree{}
		if err := tree.Decode(obj); err != nil {
			return nil, err
		}
		for _, entry := range tree.Entries {
			refs = append(refs, entry.Hash.String())
		}
	} else if t == plumbing.CommitObject {
		commit := &object.Commit{}
		if err := commit.Decode(obj); err != nil {
			return nil, err
		}
		refs = append(refs, commit.TreeHash.String())
		for _, parent := range commit.ParentHashes {
			refs = append(refs, parent.String())
		}
	} else if t == plumbing.TagObject {
		tag := &object.Tag{}
		if err := tag.Decode(obj); err == nil {
			refs = append(refs, tag.Target.String())
		}
	}

	return refs, nil
}

func (fow *FindObjectsWorker) downloadFile(filePath, baseURL string, headers map[string]string) (*http.Response, error) {
	fullURL := fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), strings.TrimLeft(filePath, "/"))

	req, err := http.NewRequest("GET", fullURL, nil)
	if err != nil {
		return nil, err
	}

	// Add headers
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	return fow.client.Do(req)
}
