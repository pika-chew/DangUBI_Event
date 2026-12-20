// Multibranch Pipeline의 GitHub Branch Source가 브랜치와 PR 탐색을 담당한다.
pipeline {
    agent any

    options {
        disableConcurrentBuilds()
        timestamps()
        timeout(time: 20, unit: 'MINUTES')
        buildDiscarder(logRotator(numToKeepStr: '30'))
    }

    environment {
        REPORT_DIR = 'reports'
        CI_NETWORK = 'ci-net-mtu1450'
        GO_IMAGE = 'golang:1.25'
        GOTESTSUM_PKG = 'gotest.tools/gotestsum@v1.13.0'
        DOCKER_IMAGE = 'docker:27.3.1-cli'
        GITLEAKS_IMAGE = 'zricethezav/gitleaks:v8.21.2'
        TRIVY_IMAGE = 'aquasec/trivy:0.58.1'
        AWS_CLI_IMAGE = 'amazon/aws-cli:2.17.0'
        AWS_CRED_ID = 'aws-ecr-jenkins'
        AWS_REGION = 'ap-northeast-2'
        AWS_ACCOUNT_ID = '821527508076'
        ECR_REPOSITORY = 'ubi-dev-user-events'
    }

    stages {
        stage('Prepare') {
            steps {
                script {
                    def tag = env.BUILD_TAG.toLowerCase().replaceAll(/[^a-z0-9_.-]/, '-')
                    if (tag.length() > 120) {
                        tag = tag.substring(tag.length() - 120)
                    }
                    env.CI_IMAGE = "dangubi-event-ci:ci-${tag}"
                }
                dir(env.REPORT_DIR) {
                    deleteDir()
                }
                sh '''
                    mkdir -p "$REPORT_DIR"
                    docker network inspect "$CI_NETWORK" >/dev/null 2>&1 \
                        || docker network create --opt com.docker.network.driver.mtu=1450 "$CI_NETWORK" >/dev/null \
                        || docker network inspect "$CI_NETWORK" >/dev/null 2>&1
                '''
            }
        }

        stage('Secret Scan') {
            steps {
                script {
                    inContainer(env.GITLEAKS_IMAGE) {
                        sh 'gitleaks detect --source . --no-banner --redact --report-path "$REPORT_DIR/gitleaks.json"'
                    }
                }
            }
        }

        stage('Lint') {
            steps {
                script {
                    withGo {
                        sh '''
                            gofmt -l cmd internal > "$REPORT_DIR/gofmt.txt"
                            if [ -s "$REPORT_DIR/gofmt.txt" ]; then
                                cat "$REPORT_DIR/gofmt.txt"
                                exit 1
                            fi
                            go vet -mod=readonly ./...
                        '''
                    }
                }
            }
        }

        stage('Test') {
            steps {
                script {
                    withGo {
                        sh 'go run "$GOTESTSUM_PKG" --junitfile "$REPORT_DIR/junit.xml" -- -mod=readonly -race -count=1 ./...'
                    }
                }
            }
            post {
                always {
                    junit allowEmptyResults: true, testResults: 'reports/junit.xml'
                }
            }
        }

        stage('Build ARM64 Image') {
            steps {
                script {
                    inContainer(env.DOCKER_IMAGE, dockerSocketArgs()) {
                        sh '''
                            docker buildx build --platform linux/arm64 --provenance=false --load -t "$CI_IMAGE" .
                            platform=$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$CI_IMAGE")
                            printf '%s\n' "$platform" > "$REPORT_DIR/image-platform.txt"
                            test "$platform" = 'linux/arm64'

                            container=$(docker create --platform linux/arm64 "$CI_IMAGE")
                            trap 'docker rm -v "$container" >/dev/null' 0
                            for entrypoint in post-confirmation vehicle-registration; do
                                docker cp "$container:/var/task/$entrypoint" - >/dev/null
                                printf '/var/task/%s\n' "$entrypoint"
                            done > "$REPORT_DIR/image-entrypoints.txt"
                        '''
                    }
                }
            }
        }

        stage('Image Scan') {
            steps {
                script {
                    inContainer(env.TRIVY_IMAGE, dockerSocketArgs()) {
                        sh '''
                            status=0
                            trivy image --image-src docker --scanners vuln --severity CRITICAL --ignore-unfixed \
                                --exit-code 1 --output "$REPORT_DIR/trivy-image.txt" "$CI_IMAGE" || status=$?
                            [ ! -f "$REPORT_DIR/trivy-image.txt" ] || cat "$REPORT_DIR/trivy-image.txt"
                            exit "$status"
                        '''
                    }
                }
            }
        }

        stage('Push to ECR') {
            when {
                allOf {
                    branch 'main'
                    not { changeRequest() }
                }
            }
            steps {
                script {
                    publishImage()
                }
            }
        }
    }

    post {
        always {
            archiveArtifacts artifacts: 'reports/**', allowEmptyArchive: true
        }
        cleanup {
            sh 'if [ -n "${CI_IMAGE:-}" ]; then docker image rm "$CI_IMAGE" >/dev/null 2>&1 || true; fi'
        }
    }
}

def withGo(Closure body) {
    inContainer(env.GO_IMAGE, '-e GOPATH=/tmp/go -e GOTOOLCHAIN=local', body)
}

def publishImage() {
    def registry = "${env.AWS_ACCOUNT_ID}.dkr.ecr.${env.AWS_REGION}.amazonaws.com"
    def tag = "${env.GIT_COMMIT.take(12)}-b${env.BUILD_NUMBER}"
    def configDir = ''
    dir(pwd(tmp: true)) {
        configDir = sh(script: 'mktemp -d "$PWD/event-ecr.XXXXXX"', returnStdout: true).trim()
    }
    try {
        withEnv([
            "DOCKER_CONFIG=${configDir}",
            "ECR_REGISTRY=${registry}",
            "ECR_IMAGE=${registry}/${env.ECR_REPOSITORY}:${tag}"
        ]) {
            withCredentials([usernamePassword(credentialsId: env.AWS_CRED_ID,
                                              usernameVariable: 'AWS_ACCESS_KEY_ID',
                                              passwordVariable: 'AWS_SECRET_ACCESS_KEY')]) {
                inContainer(env.AWS_CLI_IMAGE) {
                    sh '''
                        account=$(aws sts get-caller-identity --region "$AWS_REGION" --query Account --output text)
                        if [ "$account" != "$AWS_ACCOUNT_ID" ]; then
                            echo "Jenkins AWS 자격 증명의 계정이 Event ECR 계정과 다릅니다." >&2
                            exit 1
                        fi
                        umask 077
                        aws ecr get-login-password --region "$AWS_REGION" > "$DOCKER_CONFIG/ecr-token"
                    '''
                }
            }
            inContainer(env.DOCKER_IMAGE, dockerSocketArgs()) {
                sh '''
                    trap 'docker image rm "$ECR_IMAGE" >/dev/null 2>&1 || true' 0
                    docker login --username AWS --password-stdin "$ECR_REGISTRY" < "$DOCKER_CONFIG/ecr-token"
                    rm -f "$DOCKER_CONFIG/ecr-token"
                    docker tag "$CI_IMAGE" "$ECR_IMAGE"
                    docker push "$ECR_IMAGE"

                    repo="$ECR_REGISTRY/$ECR_REPOSITORY"
                    digests=$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$ECR_IMAGE")
                    uri=$(printf '%s\n' "$digests" | awk -v prefix="$repo@sha256:" 'index($0, prefix) == 1 { print; exit }')
                    if ! printf '%s\n' "${uri##*@}" | grep -Eq '^sha256:[0-9a-f]{64}$'; then
                        echo "Event ECR 이미지의 digest URI를 확인할 수 없습니다." >&2
                        exit 1
                    fi
                    printf '%s\n' "$uri" > "$REPORT_DIR/image-uri.txt"
                    cat "$REPORT_DIR/image-uri.txt"
                '''
            }
        }
    } finally {
        dir(configDir) {
            deleteDir()
        }
    }
}

def inContainer(String image, String args = '', Closure body) {
    docker.image(image).inside("--entrypoint= -e HOME=/tmp --network ${env.CI_NETWORK} ${args}") {
        body()
    }
}

def dockerSocketArgs() {
    def group = sh(script: 'stat -c %g /var/run/docker.sock', returnStdout: true).trim()
    return "-v /var/run/docker.sock:/var/run/docker.sock --group-add ${group}"
}
