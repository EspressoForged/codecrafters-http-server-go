package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

const CRLF = "\r\n"

type Config struct {
	Directory string
	WaitGroup sync.WaitGroup
}

type Request struct {
	Method   string
	URI      string
	Protocol string
	Headers  map[string]string
	Body     []byte
}

type Response struct {
	Status  string
	Headers map[string]string
	Body    []byte
}

func NewResponse(status string) *Response {
	return &Response{
		Status:  status,
		Headers: make(map[string]string),
		Body:    []byte{},
	}
}

func (r *Response) SetHeader(key, value string) {
	r.Headers[key] = value
}

func (r *Response) SetBody(body string) {
	r.Body = []byte(body)
	r.SetHeader("Content-Length", fmt.Sprintf("%d", len(body)))
}

func (r *Response) SetBodyBytes(body []byte) {
	r.Body = body
	r.SetHeader("Content-Length", fmt.Sprintf("%d", len(body)))
}

func (r *Response) String() string {
	var sb strings.Builder
	sb.WriteString(r.Status)
	sb.WriteString(CRLF)

	for key, value := range r.Headers {
		sb.WriteString(fmt.Sprintf("%s: %s", key, value))
		sb.WriteString(CRLF)
	}

	sb.WriteString(CRLF)
	sb.Write(r.Body)

	return sb.String()
}

func BuildRequest(reader *bufio.Reader) (Request, error) {
	request := Request{"", "", "", map[string]string{}, []byte{}}

	// Read the request line
	requestLine, err := reader.ReadString('\n')
	if err != nil {
		return request, fmt.Errorf("error reading request line: %v", err)
	}
	requestLine = strings.TrimSpace(requestLine)

	// Parse request line
	parts := strings.Split(requestLine, " ")
	if len(parts) != 3 {
		return request, errors.New("invalid request line")
	}
	request.Method = parts[0]
	request.URI = parts[1]
	request.Protocol = parts[2]

	// Read headers
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return request, fmt.Errorf("error reading headers: %v", err)
		}
		line = strings.TrimSpace(line)

		// Empty line indicates end of headers
		if line == "" {
			break
		}

		// Parse header
		colonIndex := strings.Index(line, ": ")
		if colonIndex == -1 {
			continue // Skip malformed headers
		}
		key := line[:colonIndex]
		value := line[colonIndex+2:]
		request.Headers[key] = value
	}

	// Check for Content-Length and read body if present
	if contentLengthStr, exists := request.Headers["Content-Length"]; exists {
		var contentLength int
		fmt.Sscanf(contentLengthStr, "%d", &contentLength)
		if contentLength > 0 {
			body := make([]byte, contentLength)
			_, err := io.ReadFull(reader, body)
			if err != nil {
				return request, fmt.Errorf("error reading body: %v", err)
			}
			request.Body = body
		}
	}

	// Check that the Host header is present for HTTP/1.1
	if request.Protocol == "HTTP/1.1" {
		if _, exists := request.Headers["Host"]; !exists {
			return Request{"", "", "", map[string]string{}, []byte{}}, errors.New("invalid HTTP/1.1 request: missing Host header")
		}
	}

	return request, nil
}

func handleRequest(config *Config, request Request) *Response {
	if request.URI == "/" {
		response := NewResponse("HTTP/1.1 200 OK")
		return response
	}

	if strings.HasPrefix(request.URI, "/echo/") {
		body := strings.TrimPrefix(request.URI, "/echo/")
		response := NewResponse("HTTP/1.1 200 OK")
		response.SetHeader("Content-Type", "text/plain")

		// Check if compression has been requested
		if schemes, found := request.Headers["Accept-Encoding"]; found {
			if strings.Contains(schemes, "gzip") {
				// Compress using gzip
				data := []byte(body)
				var buf bytes.Buffer
				gzWriter := gzip.NewWriter(&buf)
				_, err := gzWriter.Write(data)
				if err != nil {
					fmt.Printf("error writing to gzip writer: %v\n", err)
					return NewResponse("HTTP/1.1 500 Internal Server Error")
				}
				err = gzWriter.Close()
				if err != nil {
					fmt.Printf("error closing gzip writer: %v\n", err)
					return NewResponse("HTTP/1.1 500 Internal Server Error")
				}
				response.SetBodyBytes(buf.Bytes())
				response.SetHeader("Content-Encoding", "gzip")
				return response
			}
		}

		response.SetBody(body)
		return response
	}

	if strings.HasPrefix(request.URI, "/user-agent") {
		response := NewResponse("HTTP/1.1 200 OK")
		response.SetHeader("Content-Type", "text/plain")
		userAgent := request.Headers["User-Agent"]
		response.SetBody(userAgent)
		return response
	}

	if strings.HasPrefix(request.URI, "/files/") {
		if config.Directory == "" {
			fmt.Println("Invalid file storage directory")
			return NewResponse("HTTP/1.1 500 Internal Server Error")
		}
		fileName := strings.TrimPrefix(request.URI, "/files/")
		filePath := strings.Join([]string{config.Directory, fileName}, "")

		switch request.Method {
		case "GET":
			// Test for file existence
			_, err := os.Stat(filePath)
			if errors.Is(err, os.ErrNotExist) {
				fmt.Printf("File '%s' does not exist.\n", filePath)
				return NewResponse("HTTP/1.1 404 Not Found")
			}

			// Try to open the filepath and read the data
			content, err := os.ReadFile(filePath)
			if err != nil {
				fmt.Printf("Error reading file '%s': %v\n", filePath, err)
				return NewResponse("HTTP/1.1 404 Not Found")
			}

			response := NewResponse("HTTP/1.1 200 OK")
			response.SetHeader("Content-Type", "application/octet-stream")
			response.SetBodyBytes(content)
			return response

		case "POST":
			// 0644 grants read/write for owner, read-only for others
			filePermissions := os.FileMode(0644)

			// Write the bytes to the file
			err := os.WriteFile(filePath, request.Body, filePermissions)
			if err != nil {
				fmt.Printf("Error writing to file: %v\n", err)
				return NewResponse("HTTP/1.1 500 Internal Server Error")
			}

			fmt.Printf("Successfully wrote %d bytes to %s\n", len(request.Body), fileName)
			return NewResponse("HTTP/1.1 201 Created")

		default:
			fmt.Println("Unsupported command")
			return NewResponse("HTTP/1.1 501 Not Implemented")
		}
	}

	return NewResponse("HTTP/1.1 404 Not Found")
}

func handleConnection(config *Config, conn net.Conn) {
	defer config.WaitGroup.Done()
	defer conn.Close()

	reader := bufio.NewReader(conn)

	// Connection handling loop for persistent connections
	for {
		// Set a read timeout to prevent hanging connections
		conn.SetReadDeadline(time.Now().Add(30 * time.Second))

		// Parse the incoming request
		request, err := BuildRequest(reader)
		if err != nil {
			fmt.Printf("Error parsing request: %v\n", err)
			return // Close connection on parse error
		}

		// Handle the request and generate response
		response := handleRequest(config, request)

		// Check if client wants to close the connection
		connectionHeader := strings.ToLower(request.Headers["Connection"])
		shouldClose := connectionHeader == "close"

		// For HTTP/1.0, default is to close unless Connection: keep-alive
		if request.Protocol == "HTTP/1.0" {
			shouldClose = connectionHeader != "keep-alive"
		}

		// If we should close, add the Connection: close header to response
		if shouldClose {
			response.SetHeader("Connection", "close")
		}

		// Send the response
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err = conn.Write([]byte(response.String()))
		if err != nil {
			fmt.Printf("Error writing response: %v\n", err)
			return
		}

		// Close connection if requested or if it's HTTP/1.0 without keep-alive
		if shouldClose {
			return
		}

		// Continue the loop for persistent connections
	}
}

func main() {
	fmt.Println("Logs from your program will appear here!")

	// Populate the config
	config := Config{}
	directoryPtr := flag.String("directory", "", "directory where the files are stored, as an absolute path")
	flag.Parse()
	config.Directory = *directoryPtr

	// Create context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Set up signal handling for graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	l, err := net.Listen("tcp", "0.0.0.0:4221")
	if err != nil {
		fmt.Println("Failed to bind to port 4221")
		os.Exit(1)
	}
	defer l.Close()

	fmt.Println("Server listening on :4221")

	// Goroutine to handle shutdown signal
	go func() {
		<-sigChan
		fmt.Println("\nReceived shutdown signal, gracefully shutting down...")
		cancel()
		l.Close() // Close listener to break out of Accept loop
	}()

	// Main accept loop
acceptLoop:
	for {
		select {
		case <-ctx.Done():
			fmt.Println("Context cancelled, stopping accept loop")
			break acceptLoop
		default:
			// Set a timeout on Accept to allow periodic checking of context
			if tcpListener, ok := l.(*net.TCPListener); ok {
				tcpListener.SetDeadline(time.Now().Add(1 * time.Second))
			}

			conn, err := l.Accept()
			if err != nil {
				// Check if this is a timeout error and context is still active
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					if ctx.Err() == nil {
						continue // Timeout but no shutdown signal, keep trying
					}
				}

				// Check if we're shutting down
				if ctx.Err() != nil {
					fmt.Println("Shutting down, no longer accepting connections")
					break acceptLoop
				}

				fmt.Println("Error accepting connection:", err.Error())
				continue
			}

			// Dispatch connection to goroutine for concurrent handling
			config.WaitGroup.Add(1)
			go handleConnection(&config, conn)
		}

		// Break out of loop if context is cancelled
		if ctx.Err() != nil {
			break acceptLoop
		}
	}

	fmt.Println("Waiting for in-flight connections to complete...")

	// Wait for all goroutines to complete with timeout
	done := make(chan struct{})
	go func() {
		config.WaitGroup.Wait()
		close(done)
	}()

	// Wait for either all goroutines to finish or timeout (30 seconds)
	select {
	case <-done:
		fmt.Println("All connections completed gracefully")
	case <-time.After(30 * time.Second):
		fmt.Println("Timeout waiting for connections to complete, forcing shutdown")
	}

	fmt.Println("Server shutdown complete")
}
