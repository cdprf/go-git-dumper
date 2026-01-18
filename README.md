# Go Git Dumper

Go Git Dumper is a Go implementation of the popular git-dumper tool that extracts Git repositories from websites where they may be exposed due to misconfigurations. This tool attempts to reconstruct a complete Git repository by downloading accessible files from the `.git` directory and related files, even when directory listing is disabled.

## Features

- Extracts Git repositories from websites
- Supports concurrent downloads for faster extraction
- Handles both directory-listed and non-directory-listed `.git` folders
- Implements security measures to prevent directory traversal attacks
- Sanitizes Git config files to prevent remote code execution
- Supports proxies (SOCKS4, SOCKS5, HTTP)
- Customizable headers, user agents, and request parameters
- Batch processing from URL lists
- Output compression to ZIP archives

## Installation

First, make sure you have Go installed (version 1.19 or later). Then:

```bash
git clone https://github.com/yourusername/gogitdumper.git
cd gogitdumper
go mod tidy
go build .
```

Or install directly:

```bash
go install github.com/yourusername/gogitdumper@latest
```

## Usage

```bash
gogitdumper [OPTIONS] --url TARGET_URL [--output-dir OUTPUT_DIR]
```

### Options

- `--url`: Target URL containing the Git repository (required)
- `-l, --list`: File containing a list of URLs/domains to process
- `-o, --output-dir`: Output directory for the extracted repository (default: hostname of URL)
- `-j, --jobs`: Number of simultaneous requests (default: 20)
- `-r, --retry`: Number of request attempts before giving up (default: 3)
- `-t, --timeout`: Maximum time in seconds before giving up (default: 3)
- `-u, --user-agent`: User-Agent to use for requests (default: Firefox-like UA)
- `-H, --header`: Additional HTTP headers (can be used multiple times)
- `--proxy`: Use the specified proxy (supports socks5://, socks4://, http://)
- `--client-cert-p12`: Client certificate in PKCS#12 format
- `--client-cert-p12-password`: Password for the client certificate
- `--compress`: Compress the output directory to ZIP after download
- `--delete-after-compress`: Delete the output directory after compression (requires --compress)
- `--force-download`: Force re-download of files that already exist
- `--max-files`: Maximum number of files to download per domain (default: 15000)
- `-v, --version`: Print version information

### Examples

```bash
# Basic usage
gogitdumper --url http://example.com/.git --output-dir ./extracted_repo

# With custom headers and user agent
gogitdumper --url http://example.com/.git --header "Authorization=Bearer token" --user-agent "CustomBot/1.0"

# With proxy
gogitdumper --url http://example.com/.git --proxy socks5://127.0.0.1:1080

# Compress output to ZIP after download
gogitdumper --url http://example.com/.git --compress

# Compress output to ZIP and delete the original directory
gogitdumper --url http://example.com/.git --compress --delete-after-compress

# Process multiple URLs from a file
gogitdumper --list urls.txt --compress

# Increase concurrency and timeout
gogitdumper --url http://example.com/.git --jobs 50 --timeout 10 --retry 5
```

## How It Works

The tool operates in several phases:

1. **Detection**: Checks for the presence of `.git/HEAD` to confirm a Git repository exists
2. **Directory Listing**: Attempts to recursively download the `.git` directory if directory listing is enabled
3. **File Discovery**: If directory listing is disabled, uses various techniques to find Git objects and references
4. **Object Recovery**: Downloads Git objects (commits, trees, blobs) by analyzing references
5. **Checkout**: Recovers the working tree using Git operations

## Security Warning

**Use this software at your own risk!**

You should know that if the repository you are downloading is controlled by an attacker, this could lead to remote code execution on your machine. This tool is intended for security professionals and researchers to assess the security of their own systems.

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request. For major changes, please open an issue first to discuss what you would like to change.

## License

This project is licensed under the MIT License - see the LICENSE file for details.