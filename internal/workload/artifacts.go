package workload

// JUnit5Build is the dependency set a cold `mvn test` pulls for a small
// JUnit 5 assignment like ECE 422C's A3 starter: the JUnit Jupiter and
// Platform artifacts plus the compiler, resources and Surefire plugins and
// their parents. It is a hand-assembled approximation (real resolution also
// fetches checksums and a few more transitive plugin dependencies), used so
// the demo moves a realistic number of files of realistic sizes.
var JUnit5Build = func() []string {
	type gav struct {
		path    string // group/artifact/version/artifact-version
		pomOnly bool
	}
	coords := []gav{
		{"org/junit/junit-bom/5.10.2/junit-bom-5.10.2", true},
		{"org/junit/jupiter/junit-jupiter/5.10.2/junit-jupiter-5.10.2", false},
		{"org/junit/jupiter/junit-jupiter-api/5.10.2/junit-jupiter-api-5.10.2", false},
		{"org/junit/jupiter/junit-jupiter-engine/5.10.2/junit-jupiter-engine-5.10.2", false},
		{"org/junit/jupiter/junit-jupiter-params/5.10.2/junit-jupiter-params-5.10.2", false},
		{"org/junit/platform/junit-platform-commons/1.10.2/junit-platform-commons-1.10.2", false},
		{"org/junit/platform/junit-platform-engine/1.10.2/junit-platform-engine-1.10.2", false},
		{"org/junit/platform/junit-platform-launcher/1.10.2/junit-platform-launcher-1.10.2", false},
		{"org/opentest4j/opentest4j/1.3.0/opentest4j-1.3.0", false},
		{"org/apiguardian/apiguardian-api/1.1.2/apiguardian-api-1.1.2", false},
		{"org/apache/apache/31/apache-31", true},
		{"org/apache/maven/maven-parent/41/maven-parent-41", true},
		{"org/apache/maven/plugins/maven-plugins/41/maven-plugins-41", true},
		{"org/apache/maven/plugins/maven-resources-plugin/3.3.1/maven-resources-plugin-3.3.1", false},
		{"org/apache/maven/plugins/maven-compiler-plugin/3.13.0/maven-compiler-plugin-3.13.0", false},
		{"org/apache/maven/plugins/maven-surefire-plugin/3.2.5/maven-surefire-plugin-3.2.5", false},
		{"org/apache/maven/surefire/surefire/3.2.5/surefire-3.2.5", true},
		{"org/apache/maven/surefire/surefire-api/3.2.5/surefire-api-3.2.5", false},
		{"org/apache/maven/surefire/surefire-booter/3.2.5/surefire-booter-3.2.5", false},
		{"org/apache/maven/surefire/maven-surefire-common/3.2.5/maven-surefire-common-3.2.5", false},
		{"org/apache/maven/surefire/surefire-extensions-api/3.2.5/surefire-extensions-api-3.2.5", false},
		{"org/apache/maven/surefire/surefire-logger-api/3.2.5/surefire-logger-api-3.2.5", false},
		{"org/apache/maven/surefire/surefire-shared-utils/3.2.5/surefire-shared-utils-3.2.5", false},
		{"org/apache/maven/surefire/surefire-providers/3.2.5/surefire-providers-3.2.5", true},
		{"org/apache/maven/surefire/surefire-junit-platform/3.2.5/surefire-junit-platform-3.2.5", false},
		{"org/apache/maven/surefire/common-java5/3.2.5/common-java5-3.2.5", false},
		{"org/apache/maven/shared/maven-filtering/3.3.1/maven-filtering-3.3.1", false},
		{"org/codehaus/plexus/plexus-utils/3.5.1/plexus-utils-3.5.1", false},
		{"org/codehaus/plexus/plexus-java/1.2.0/plexus-java-1.2.0", false},
		{"org/codehaus/plexus/plexus-compiler-api/2.15.0/plexus-compiler-api-2.15.0", false},
		{"org/codehaus/plexus/plexus-compiler-manager/2.15.0/plexus-compiler-manager-2.15.0", false},
		{"org/codehaus/plexus/plexus-compiler-javac/2.15.0/plexus-compiler-javac-2.15.0", false},
		{"org/ow2/asm/asm/9.6/asm-9.6", false},
		{"com/thoughtworks/qdox/qdox/2.0.3/qdox-2.0.3", false},
		{"commons-io/commons-io/2.15.1/commons-io-2.15.1", false},
	}
	var out []string
	for _, c := range coords {
		out = append(out, c.path+".pom")
		if !c.pomOnly {
			out = append(out, c.path+".jar")
		}
	}
	return out
}()
