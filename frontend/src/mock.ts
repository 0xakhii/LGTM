import type { Language, RunResult } from './types';

const goExample = `package main

import (
	"fmt"
	"sync"
)

type Shape interface {
	Name() string
	Area() float64
}

type Rect struct{ W, H float64 }
type Circle struct{ R float64 }

func (r Rect) Name() string    { return "rectangle" }
func (r Rect) Area() float64   { return r.W * r.H }
func (c Circle) Name() string  { return "circle" }
func (c Circle) Area() float64 { return 3.14159 * c.R * c.R }

func main() {
	shapes := []Shape{Rect{3, 4}, Circle{2}, Rect{5, 5}}
	lines := make([]string, len(shapes))
	areas := make(chan float64, len(shapes))

	var wg sync.WaitGroup
	for i, s := range shapes {
		wg.Add(1)
		go func(i int, s Shape) {
			defer wg.Done()
			lines[i] = fmt.Sprintf("%-10s area = %6.2f", s.Name(), s.Area())
			areas <- s.Area()
		}(i, s)
	}
	wg.Wait()
	close(areas)

	for _, l := range lines {
		fmt.Println(l)
	}
	total := 0.0
	for a := range areas {
		total += a
	}
	fmt.Printf("total area = %.2f\\n", total)
}
`;

const rustExample = `use std::fmt;

struct Point { x: i32, y: i32 }

impl fmt::Display for Point {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        write!(f, "({}, {})", self.x, self.y)
    }
}

fn main() {
    let points: Vec<Point> = (1..=3).map(|n| Point { x: n, y: n * n }).collect();
    for p in &points {
        println!("point {}", p);
    }
}
`;

const cExample = `#include <stdio.h>

int main(void) {
    for (int i = 1; i <= 5; i++) {
        printf("%d squared is %d\\n", i, i * i);
    }
    return 0;
}
`;

const cppExample = `#include <iostream>
#include <vector>

int main() {
    std::cout << "Hello from WebAssembly with C++!" << std::endl;
    std::vector<int> numbers = {1, 2, 3, 4, 5};
    for (int n : numbers) {
        std::cout << n << " squared is " << (n * n) << std::endl;
    }
    return 0;
}
`;

const pythonExample = `def main():
    print("Hello from WebAssembly with Python!")
    for i in range(1, 6):
        print(f"{i} squared is {i * i}")

if __name__ == "__main__":
    main()
`;

export async function mockLanguages(): Promise<Language[]> {
  return [
    { id: 'go', label: 'Go', monacoId: 'go', fileName: 'main.go', example: goExample },
    { id: 'rust', label: 'Rust', monacoId: 'rust', fileName: 'main.rs', example: rustExample },
    { id: 'c', label: 'C', monacoId: 'c', fileName: 'main.c', example: cExample },
    { id: 'cpp', label: 'C++', monacoId: 'cpp', fileName: 'main.cpp', example: cppExample },
    { id: 'python', label: 'Python', monacoId: 'python', fileName: 'main.py', example: pythonExample },
  ];
}

const sleep = (ms: number, signal: AbortSignal) =>
  new Promise<void>((resolve, reject) => {
    const t = setTimeout(resolve, ms);
    signal.addEventListener('abort', () => {
      clearTimeout(t);
      reject(new DOMException('Aborted', 'AbortError'));
    });
  });

const hex = (n: number) =>
  Array.from(crypto.getRandomValues(new Uint8Array(n)), (b) => b.toString(16).padStart(2, '0')).join('');

// Mock behaviour so every UI state can be exercised without the backend:
//   a line containing "undefined" -> compile error on that line
//   code containing "for {}"      -> time limit reached
//   anything else                 -> success
export async function mockRun(_language: string, code: string, signal: AbortSignal): Promise<RunResult> {
  await sleep(900, signal);
  const traceId = hex(16);
  const codeHash = hex(8);

  const badLine = code.split('\n').findIndex((l) => l.includes('undefined'));
  if (badLine >= 0) {
    const message = `./main.go:${badLine + 1}:2: undefined: foo`;
    return {
      ok: false, stdout: '', stderr: message, exitCode: 1, traceId, codeHash,
      error: { stage: 'compile', message, line: badLine + 1 },
      timings: { compileMs: 41, runMs: 0, ipfsMs: 0 },
    };
  }
  if (code.includes('for {}')) {
    return {
      ok: false, stdout: '', stderr: '', exitCode: -1, traceId, codeHash,
      error: { stage: 'timeout', message: 'The program was stopped after 5 seconds.' },
      timings: { compileMs: 1180, runMs: 5000, ipfsMs: 0 },
    };
  }
  return {
    ok: false, exitCode: 1337, traceId, codeHash,
    stdout: 'rectangle  area =  12.00\ncircle     area =  12.57\nrectangle  area =  25.00\ntotal area = 49.57\n',
    stderr: 'backend not connected yet',
    cid: 'bafybeigdyrzt5sfp7udm7hu76uh7y26nf3efuylqabf3oclgtqy55fbzdi',
    timings: { compileMs: 1180, runMs: 5, ipfsMs: 142 },
  };
}
