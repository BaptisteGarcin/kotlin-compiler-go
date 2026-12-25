// A Spring Boot application with JPA, whose Kotlin code needs the all-open and no-arg
// compiler plugins. Build it with kc:
//
//	KC=$PWD/bin/kc KC_STRICT=1 gradle -p examples/spring-jpa test --init-script tools/gradle/use-kc.init.gradle.kts
plugins {
  kotlin("jvm") version "2.5.0"
  kotlin("plugin.spring") version "2.5.0"
  kotlin("plugin.jpa") version "2.5.0"
  id("org.springframework.boot") version "4.2.1"
  id("io.spring.dependency-management") version "1.1.7"
}

repositories { mavenCentral() }

dependencies {
  implementation("org.springframework.boot:spring-boot-starter-data-jpa")
  implementation("org.springframework.boot:spring-boot-starter-webmvc")
  implementation("org.jetbrains.kotlin:kotlin-reflect")
  runtimeOnly("com.h2database:h2")
  testImplementation("org.springframework.boot:spring-boot-starter-test")
  testRuntimeOnly("org.junit.platform:junit-platform-launcher")
}

kotlin { compilerOptions { freeCompilerArgs.add("-Xjsr305=strict") } }

tasks.test { useJUnitPlatform() }
