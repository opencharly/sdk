package schema

#LocalSetup: {description!: string, port: *8080 | int}
#Plain: {description!: string}

// A deployment kind has its row, and core derives the body from it (D-SCH-10).
#FarHostKind: {create: {port?: int}, top: ["create"]}
